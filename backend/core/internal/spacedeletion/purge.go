package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// ObjectStore — минимальный контракт хранилища, нужный очистке. Production-
// клиент storage.Client реализует его без адаптера.
type ObjectStore interface {
	ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error)
	DeleteObject(ctx context.Context, key string) error
}

// Run запускает планировщик: первый проход выполняется сразу при старте (это
// продолжает очистку после перезапуска), далее — каждые Interval.
func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	pass := func() {
		purged, err := s.ProcessDue(ctx, logger)
		if err != nil {
			logWarn(logger, "проход очистки пространств не выполнен", err)
			return
		}
		if purged > 0 {
			if logger != nil {
				logger.Info("пространства очищены", "count", purged)
			}
		}
	}

	pass()
	ticker := time.NewTicker(s.options.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pass()
		}
	}
}

// ProcessDue выполняет один проход: переводит истёкшие pending_deletion в
// purging и продолжает незавершённую очистку. Проходы разных экземпляров
// сериализуются advisory lock; без блокировки проход пропускается.
//
// Сбой одного пространства не прерывает остальные: ошибки собираются, но
// очистка следующего пространства выполняется.
func (s *Service) ProcessDue(ctx context.Context, logger *slog.Logger) (int, error) {
	if s.pool == nil || s.objects == nil {
		return 0, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.PassTimeout)
	defer cancel()

	release, acquired, err := s.lockPass(ctx)
	if err != nil {
		return 0, err
	}
	if !acquired {
		return 0, nil
	}
	defer release()

	var firstErr error
	remember := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	dueIDs, err := s.spaceIDs(ctx, `SELECT id::text FROM spaces WHERE state = 'pending_deletion'`)
	if err != nil {
		return 0, err
	}
	for _, spaceID := range dueIDs {
		started, err := s.transitionToPurging(ctx, spaceID)
		if err != nil {
			logWarn(logger, "переход в purging не выполнен", err)
			remember(err)
			continue
		}
		if started && logger != nil {
			logger.Info("пространство переведено в purging", "space_id", spaceID)
		}
	}

	purgingIDs, err := s.spaceIDs(ctx, `SELECT id::text FROM spaces WHERE state = 'purging'`)
	if err != nil {
		return 0, err
	}
	purged := 0
	for _, spaceID := range purgingIDs {
		done, err := s.purgeSpace(ctx, spaceID)
		if err != nil {
			logWarn(logger, "очистка пространства не завершена", err)
			remember(err)
			continue
		}
		if done {
			purged++
			if logger != nil {
				logger.Info("пространство очищено", "space_id", spaceID)
			}
		}
	}
	return purged, firstErr
}

// CheckDue — проверка срока при запросе: если пространство ещё в
// pending_deletion и плановая дата очистки наступила, переход в purging
// фиксируется отдельной транзакцией, не дожидаясь следующего тика. Очистка S3
// и строк PostgreSQL выполняется обычным проходом планировщика: запрос только
// делает переход durable и не удаляет данные.
//
// Advisory-блокировки общие с планировщиком: при занятости проверка
// пропускается, и переход выполнит очередной проход.
func (s *Service) CheckDue(ctx context.Context, spaceID string) (bool, error) {
	if s.pool == nil {
		return false, ErrUnavailable
	}
	if spaceID == "" {
		return false, ErrNotOwner
	}

	ctx, cancel := context.WithTimeout(ctx, dueCheckTimeout)
	defer cancel()

	release, acquired, err := s.lockPass(ctx)
	if err != nil {
		return false, err
	}
	if !acquired {
		return false, nil
	}
	defer release()

	return s.transitionToPurging(ctx, spaceID)
}

// lockPass берёт advisory-блокировки прохода очистки и сверки экспорта на
// выделенном соединении. acquired == false означает, что проход уже идёт:
// вызывающая сторона пропускает работу, не дожидаясь блокировки.
func (s *Service) lockPass(ctx context.Context) (release func(), acquired bool, err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, false, unavailable(err)
	}

	var purgeLocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, PurgeLockKey).
		Scan(&purgeLocked); err != nil {
		conn.Release()
		return nil, false, unavailable(err)
	}
	if !purgeLocked {
		conn.Release()
		return nil, false, nil
	}

	// Та же блокировка, что у создания и сверки экспорта: незавершённая
	// загрузка не может оставить объект без записи в манифесте.
	var exportLocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, export.ReconcileLockKey).
		Scan(&exportLocked); err != nil {
		unlockAdvisory(conn, PurgeLockKey)
		conn.Release()
		return nil, false, unavailable(err)
	}
	if !exportLocked {
		unlockAdvisory(conn, PurgeLockKey)
		conn.Release()
		return nil, false, nil
	}

	return func() {
		unlockAdvisory(conn, export.ReconcileLockKey)
		unlockAdvisory(conn, PurgeLockKey)
		conn.Release()
	}, true, nil
}

func unlockAdvisory(conn *pgxpool.Conn, key int64) {
	unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, key)
}

// transitionToPurging фиксирует переход pending_deletion → purging отдельной
// транзакцией. Плановая дата пересчитывается под блокировкой строки; до её
// наступления переход не выполняется.
func (s *Service) transitionToPurging(ctx context.Context, spaceID string) (bool, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		state          string
		deletionStart  *time.Time
		purgeNotBefore *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT state, deletion_started_at, purge_not_before
		FROM spaces
		WHERE id = $1
		FOR NO KEY UPDATE`,
		spaceID,
	).Scan(&state, &deletionStart, &purgeNotBefore)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, unavailable(err)
	}
	if state != statePendingDeletion {
		return false, nil
	}
	if deletionStart == nil || purgeNotBefore == nil {
		return false, fmt.Errorf("%w: у пространства нет срока очистки", ErrUnavailable)
	}

	lastAuthority, err := lastRequiredAuthorityEnd(ctx, tx, spaceID)
	if err != nil {
		return false, err
	}
	effective := EffectiveAt(*purgeNotBefore, lastAuthority)
	if now.Before(effective) {
		return false, nil
	}

	tag, err := tx.Exec(ctx, `
		UPDATE spaces
		SET state = 'purging',
		    purge_effective_at = $2,
		    purge_started_at = $3
		WHERE id = $1 AND state = 'pending_deletion'`,
		spaceID, effective, now,
	)
	if err != nil {
		return false, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	if err := insertAudit(ctx, tx, now, "space_purge_started", spaceID, "", "success", `{}`); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, unavailable(err)
	}
	return true, nil
}

// purgeSpace выполняет идемпотентную очистку одного пространства. Сначала
// строится полный манифест S3-ключей и фиксируется в PostgreSQL, затем объекты
// удаляются пачками, и только после этого удаляются строки PostgreSQL.
func (s *Service) purgeSpace(ctx context.Context, spaceID string) (bool, error) {
	var state string
	if err := s.pool.QueryRow(ctx, `SELECT state FROM spaces WHERE id = $1`, spaceID).
		Scan(&state); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, unavailable(err)
	}
	switch state {
	case statePurging:
	case statePurged:
		return false, nil
	default:
		return false, nil
	}

	seen := 0
	for attempt := 0; attempt < manifestAttempts; attempt++ {
		inserted, err := s.ensureManifest(ctx, spaceID)
		if err != nil {
			return false, err
		}
		seen += inserted
		if err := s.deleteManifestObjects(ctx, spaceID); err != nil {
			return false, err
		}
		remaining, err := s.pendingObjects(ctx, spaceID)
		if err != nil {
			return false, err
		}
		if remaining > 0 {
			return false, fmt.Errorf("%w: осталось %d объектов манифеста", ErrUnavailable, remaining)
		}
		// Повторное перечисление ловит объект, загруженный параллельно с
		// первым проходом. После purging новый экспорт запрещён, поэтому
		// ожидается ноль новых ключей.
		extra, err := s.ensureManifest(ctx, spaceID)
		if err != nil {
			return false, err
		}
		if extra == 0 {
			break
		}
		seen += extra
		if attempt == manifestAttempts-1 {
			return false, fmt.Errorf("%w: манифест S3 не стабилизировался", ErrUnavailable)
		}
	}

	return s.purgeRows(ctx, spaceID)
}

// ensureManifest перечисляет объекты пространства в purge_objects и
// возвращает число новых ключей. Манифест фиксируется до удаления S3.
func (s *Service) ensureManifest(ctx context.Context, spaceID string) (int, error) {
	accounts, err := s.spaceAccountIDs(ctx, spaceID)
	if err != nil {
		return 0, err
	}
	allowed := make(map[string]struct{}, len(accounts))
	for _, accountID := range accounts {
		allowed[accountID] = struct{}{}
	}

	keys := make(map[string]struct{}, 8)
	if len(accounts) > 0 {
		rows, err := s.pool.Query(ctx, `
			SELECT ea.object_key
			FROM export_artifacts ea
			JOIN memberships m ON m.account_id = ea.account_id
			WHERE m.space_id = $1`,
			spaceID,
		)
		if err != nil {
			return 0, unavailable(err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return 0, unavailable(err)
			}
			keys[key] = struct{}{}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, unavailable(err)
		}
	}

	for _, accountID := range accounts {
		listCtx, cancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
		items, err := s.objects.ListObjects(listCtx, s.options.ObjectPrefix+accountID+"/")
		cancel()
		if err != nil {
			return 0, fmt.Errorf("%w: перечисление объектов не выполнено", ErrUnavailable)
		}
		for _, item := range items {
			keys[item.Key] = struct{}{}
		}
	}

	inserted := 0
	for key := range keys {
		if !validObjectKey(key, s.options.ObjectPrefix, allowed) {
			return 0, fmt.Errorf("%w: ключ манифеста вне пространства", ErrUnavailable)
		}
	}
	if len(keys) == 0 {
		return 0, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for key := range keys {
		tag, err := tx.Exec(ctx, `
			INSERT INTO purge_objects (space_id, object_key)
			VALUES ($1, $2)
			ON CONFLICT (space_id, object_key) DO NOTHING`,
			spaceID, key,
		)
		if err != nil {
			return 0, unavailable(err)
		}
		inserted += int(tag.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, unavailable(err)
	}
	return inserted, nil
}

// deleteManifestObjects удаляет объекты пачками и фиксирует deleted_at.
// Отсутствующий объект считается успехом; сбой S3 оставляет deleted_at NULL,
// и следующий проход повторит попытку.
func (s *Service) deleteManifestObjects(ctx context.Context, spaceID string) error {
	accounts, err := s.spaceAccountIDs(ctx, spaceID)
	if err != nil {
		return err
	}
	allowed := make(map[string]struct{}, len(accounts))
	for _, accountID := range accounts {
		allowed[accountID] = struct{}{}
	}

	for {
		keys, err := s.pendingManifestKeys(ctx, spaceID, s.options.BatchSize)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}

		var firstErr error
		for _, key := range keys {
			if !validObjectKey(key, s.options.ObjectPrefix, allowed) {
				// Произвольный ключ не удаляется: очистка останавливается,
				// пространство остаётся в purging для разбора.
				return fmt.Errorf("%w: ключ объекта вне пространства", ErrUnavailable)
			}
			deleteCtx, cancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
			err := s.objects.DeleteObject(deleteCtx, key)
			cancel()
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%w: удаление объекта не выполнено", ErrUnavailable)
				}
				continue
			}
			if _, err := s.pool.Exec(ctx, `
				UPDATE purge_objects
				SET deleted_at = $3
				WHERE space_id = $1 AND object_key = $2 AND deleted_at IS NULL`,
				spaceID, key, s.Now(),
			); err != nil {
				return unavailable(err)
			}
		}
		if firstErr != nil {
			return firstErr
		}
	}
}

func (s *Service) pendingManifestKeys(ctx context.Context, spaceID string, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT object_key
		FROM purge_objects
		WHERE space_id = $1 AND deleted_at IS NULL
		ORDER BY object_key
		LIMIT $2`,
		spaceID, limit,
	)
	if err != nil {
		return nil, unavailable(err)
	}
	defer rows.Close()

	keys := make([]string, 0, limit)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, unavailable(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable(err)
	}
	return keys, nil
}

func (s *Service) pendingObjects(ctx context.Context, spaceID string) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM purge_objects
		WHERE space_id = $1 AND deleted_at IS NULL`,
		spaceID,
	).Scan(&count)
	if err != nil {
		return 0, unavailable(err)
	}
	return count, nil
}

// purgeRows удаляет строки PostgreSQL одной транзакцией в порядке, безопасном
// для внешних ключей. Ключи S3 уже удалены, а purge_objects удаляется последним.
func (s *Service) purgeRows(ctx context.Context, spaceID string) (bool, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var state string
	err = tx.QueryRow(ctx, `
		SELECT state FROM spaces WHERE id = $1 FOR NO KEY UPDATE`,
		spaceID,
	).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, unavailable(err)
	}
	if state == statePurged {
		return false, nil
	}
	if state != statePurging {
		return false, nil
	}

	// Незавершённый манифест запрещает удаление строк: ключи объектов были бы
	// потеряны вместе со ссылками на S3.
	remaining, err := s.pendingObjectsTx(ctx, tx, spaceID)
	if err != nil {
		return false, err
	}
	if remaining > 0 {
		return false, fmt.Errorf("%w: манифест S3 не завершён", ErrUnavailable)
	}

	accountIDs, err := s.spaceAccountIDsTx(ctx, tx, spaceID)
	if err != nil {
		return false, err
	}

	// 1. Указатель владельца снимается до удаления членств.
	if _, err := tx.Exec(ctx, `UPDATE spaces SET owner_membership_id = NULL WHERE id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}
	// 2. Передачи и приглашения не переживают пространство.
	if _, err := tx.Exec(ctx, `DELETE FROM ownership_transfers WHERE space_id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM invitations WHERE space_id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}
	// 3. Членства.
	if _, err := tx.Exec(ctx, `DELETE FROM memberships WHERE space_id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}

	// 4. Данные доступа каждого аккаунта пространства. Список получен до
	// удаления членств и ограничен максимум двумя участниками.
	for _, accountID := range accountIDs {
		for _, statement := range []string{
			`DELETE FROM sessions WHERE account_id = $1`,
			`DELETE FROM recovery_codes WHERE account_id = $1`,
			`DELETE FROM recovery_grants WHERE account_id = $1`,
			`DELETE FROM export_artifacts WHERE account_id = $1`,
			`DELETE FROM notifications WHERE account_id = $1`,
		} {
			if _, err := tx.Exec(ctx, statement, accountID); err != nil {
				return false, unavailable(err)
			}
		}
	}
	// Уведомления, ссылающиеся на пространство без активного аккаунта.
	if _, err := tx.Exec(ctx, `DELETE FROM notifications WHERE space_id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}
	// 5. Аккаунты: после этого не остаётся персональных данных.
	for _, accountID := range accountIDs {
		if _, err := tx.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, accountID); err != nil {
			return false, unavailable(err)
		}
	}
	// 6. Аудит пространства и манифест очистки.
	if _, err := tx.Exec(ctx, `DELETE FROM audit_events WHERE space_id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM purge_objects WHERE space_id = $1`, spaceID); err != nil {
		return false, unavailable(err)
	}

	// 7. Терминальная техническая запись: только идентификатор, состояние и
	// время очистки. Персональных данных и указателя владельца нет, поэтому
	// частичный уникальный индекс действующего пространства не блокирует
	// повторную настройку.
	tag, err := tx.Exec(ctx, `
		UPDATE spaces
		SET state = 'purged',
		    purged_at = $2,
		    deletion_started_at = NULL,
		    purge_not_before = NULL,
		    purge_effective_at = NULL
		WHERE id = $1 AND state = 'purging'`,
		spaceID, now,
	)
	if err != nil {
		return false, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, unavailable(err)
	}
	return true, nil
}

func (s *Service) spaceAccountIDs(ctx context.Context, spaceID string) ([]string, error) {
	return s.spaceAccountIDsFrom(ctx, s.pool, spaceID)
}

func (s *Service) spaceAccountIDsTx(ctx context.Context, tx pgx.Tx, spaceID string) ([]string, error) {
	return s.spaceAccountIDsFrom(ctx, tx, spaceID)
}

// spaceAccountIDsFrom читает владельцев строк, ограничиваясь пространством.
func (s *Service) spaceAccountIDsFrom(ctx context.Context, db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, spaceID string,
) ([]string, error) {
	rows, err := db.Query(ctx, `
		SELECT account_id::text FROM memberships WHERE space_id = $1 ORDER BY account_id`,
		spaceID,
	)
	if err != nil {
		return nil, unavailable(err)
	}
	defer rows.Close()

	ids := make([]string, 0, 2)
	for rows.Next() {
		var accountID string
		if err := rows.Scan(&accountID); err != nil {
			return nil, unavailable(err)
		}
		ids = append(ids, accountID)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable(err)
	}
	return ids, nil
}

func (s *Service) pendingObjectsTx(ctx context.Context, tx pgx.Tx, spaceID string) (int, error) {
	var count int
	err := tx.QueryRow(ctx, `
		SELECT count(*) FROM purge_objects
		WHERE space_id = $1 AND deleted_at IS NULL`,
		spaceID,
	).Scan(&count)
	if err != nil {
		return 0, unavailable(err)
	}
	return count, nil
}

func (s *Service) spaceIDs(ctx context.Context, query string) ([]string, error) {
	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, unavailable(err)
	}
	defer rows.Close()

	ids := make([]string, 0, 4)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, unavailable(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable(err)
	}
	return ids, nil
}

// validObjectKey проверяет, что ключ принадлежит приватному префиксу
// пространства: exports/<account_id>/<объект>. Аккаунт обязан входить в
// пространство, а путь не содержит выхода из префикса.
func validObjectKey(key, prefix string, allowed map[string]struct{}) bool {
	if key == "" || len(key) > 1024 || !strings.HasPrefix(key, prefix) {
		return false
	}
	rest := key[len(prefix):]
	accountID, name, ok := strings.Cut(rest, "/")
	if !ok || accountID == "" || name == "" {
		return false
	}
	if _, ok := allowed[accountID]; !ok {
		return false
	}
	if strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func logWarn(logger *slog.Logger, message string, err error) {
	if logger == nil || err == nil {
		return
	}
	logger.Warn(message, "error", err.Error())
}

var _ ObjectStore = (*storage.Client)(nil)
