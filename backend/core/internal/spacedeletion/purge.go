package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/storage"
)

// ObjectStore — минимальный контракт хранилища, нужный очистке. Production-
// клиент storage.Client реализует его без адаптера.
type ObjectStore interface {
	ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error)
	DeleteObject(ctx context.Context, key string) error
}

// Run запускает планировщик: первый проход выполняется сразу при старте (это
// продолжает очистку после перезапуска), далее — каждые Interval. После
// отмены родительского контекста новый проход не начинается.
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

	if ctx.Err() != nil {
		return
	}
	pass()
	ticker := time.NewTicker(s.options.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			pass()
		}
	}
}

// ProcessDue выполняет один проход и сохраняет прежний публичный контракт:
// число полностью очищенных пространств и первую ошибку. Типизированный
// результат доступен через ProcessPass.
func (s *Service) ProcessDue(ctx context.Context, logger *slog.Logger) (int, error) {
	return compatibleProcessDue(s.processPass(ctx, TriggerTick, 0, logger))
}

// ProcessPass выполняет один проход и возвращает типизированный результат.
// Trigger и Attempt фиксируются в результате; повторы и событийный цикл
// появятся в разделах 4 и 6. Переход внутри прохода не создаёт отдельный Wake:
// тот же проход продолжает очистку.
func (s *Service) ProcessPass(ctx context.Context) PassResult {
	return s.processPass(ctx, TriggerTick, 0, nil)
}

// processPass — единственная реализация прохода. Оба публичных пути вызывают
// её и различаются только обёрткой результата; logger сохраняет существующее
// совместимое логирование и не является новым диагностическим контрактом.
func (s *Service) processPass(ctx context.Context, trigger Trigger, attempt int,
	logger *slog.Logger,
) (res PassResult) {
	started := time.Now()
	facts := passFacts{trigger: trigger, attempt: attempt}

	var (
		release func() LockReport
	)
	defer func() {
		if release != nil {
			facts.mergeCleanup(release())
		}
		facts.parentErr = ctx.Err()
		facts.duration = time.Since(started)
		res = facts.result()
	}()

	if !s.passReady() {
		facts.recordError(ErrUnavailable)
		return
	}

	passCtx, cancel := context.WithTimeout(ctx, s.options.PassTimeout)
	defer cancel()
	defer func() {
		facts.passErr = passCtx.Err()
	}()

	lock := s.lockPass(passCtx)
	if lock.err != nil {
		facts.recordError(lock.err)
		if lock.hasReport {
			facts.mergeCleanup(lock.report)
		}
		return
	}
	if !lock.acquired {
		facts.skip = lock.outcome
		if lock.hasReport {
			facts.mergeCleanup(lock.report)
		}
		return
	}
	release = lock.release

	dueIDs, err := s.pendingSpaceIDs(passCtx)
	if err != nil {
		facts.recordError(err)
		return
	}
	failedSpaces := make(map[string]struct{}, len(dueIDs))
	recordSpaceError := func(spaceID string, err error) {
		facts.recordError(err)
		if _, seen := failedSpaces[spaceID]; !seen {
			failedSpaces[spaceID] = struct{}{}
			facts.failed++
		}
	}

	transitioned := make(map[string]struct{}, len(dueIDs))
	for _, spaceID := range dueIDs {
		began, err := s.transitionSpace(passCtx, spaceID)
		if err != nil {
			logWarn(logger, "переход в purging не выполнен", err)
			recordSpaceError(spaceID, err)
			continue
		}
		if began {
			facts.transitioned++
			transitioned[spaceID] = struct{}{}
			if logger != nil {
				logger.Info("пространство переведено в purging", "space_id", spaceID)
			}
		}
	}

	purgingIDs, err := s.purgingSpaceIDs(passCtx)
	if err != nil {
		facts.recordError(err)
		return
	}
	completed := make(map[string]struct{}, len(purgingIDs))
	for _, spaceID := range purgingIDs {
		done, err := s.purgeSpaceStep(passCtx, spaceID)
		if err != nil {
			logWarn(logger, "очистка пространства не завершена", err)
			recordSpaceError(spaceID, err)
			continue
		}
		completed[spaceID] = struct{}{}
		if done {
			facts.purged++
			if logger != nil {
				logger.Info("пространство очищено", "space_id", spaceID)
			}
		}
	}

	facts.workObserved = facts.transitioned > 0 || facts.purged > 0 || len(purgingIDs) > 0
	for spaceID := range transitioned {
		if _, done := completed[spaceID]; !done {
			// Переход подтверждён, но физическая очистка тем же проходом не
			// завершена и ошибки нет: это не succeeded.
			facts.incomplete = true
			break
		}
	}
	return
}

// compatibleProcessDue отображает типизированный результат в прежнюю
// сигнатуру ProcessDue.
func compatibleProcessDue(result PassResult) (int, error) {
	return result.Purged, result.ResultError()
}

// passSteps — внутренняя тестовая граница шагов прохода. В production nil,
// поэтому используются реальные методы Service. Поля позволяют проверить
// проводку cleanup и классификации через processPass/checkDue без реального
// PostgreSQL и S3; публичный API не меняется.
type passSteps struct {
	pendingIDs func(context.Context) ([]string, error)
	purgingIDs func(context.Context) ([]string, error)
	transition func(context.Context, string) (bool, error)
	purge      func(context.Context, string) (bool, error)
}

// passReady сообщает, что у сервиса есть всё для прохода: либо реальные
// PostgreSQL и S3, либо тестовая граница шагов.
func (s *Service) passReady() bool {
	if s.passSteps != nil {
		return true
	}
	return s.pool != nil && s.objects != nil
}

func (s *Service) pendingSpaceIDs(ctx context.Context) ([]string, error) {
	if s.passSteps != nil && s.passSteps.pendingIDs != nil {
		return s.passSteps.pendingIDs(ctx)
	}
	return s.spaceIDs(ctx, `SELECT id::text FROM spaces WHERE state = 'pending_deletion'`)
}

func (s *Service) purgingSpaceIDs(ctx context.Context) ([]string, error) {
	if s.passSteps != nil && s.passSteps.purgingIDs != nil {
		return s.passSteps.purgingIDs(ctx)
	}
	return s.spaceIDs(ctx, `SELECT id::text FROM spaces WHERE state = 'purging'`)
}

func (s *Service) transitionSpace(ctx context.Context, spaceID string) (bool, error) {
	if s.passSteps != nil && s.passSteps.transition != nil {
		return s.passSteps.transition(ctx, spaceID)
	}
	return s.transitionToPurging(ctx, spaceID)
}

func (s *Service) purgeSpaceStep(ctx context.Context, spaceID string) (bool, error) {
	if s.passSteps != nil && s.passSteps.purge != nil {
		return s.passSteps.purge(ctx, spaceID)
	}
	return s.purgeSpace(ctx, spaceID)
}

// dueResult — внутренний типизированный результат перехода в purging.
type dueResult struct {
	Transitioned  bool
	Skipped       bool
	Reason        string
	CleanupFailed bool
	CleanupReason string
	// CleanupErr сохраняет типизированную cleanup-причину на внутреннем
	// уровне. Публичный CheckDue по-прежнему возвращает ErrUnavailable.
	CleanupErr error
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
	result, err := s.checkDue(ctx, spaceID)
	return compatibleCheckDue(result, err)
}

func (s *Service) checkDue(ctx context.Context, spaceID string) (res dueResult, err error) {
	if s.pool == nil && s.passSteps == nil {
		return res, ErrUnavailable
	}
	if spaceID == "" {
		return res, ErrNotOwner
	}

	// parent сохраняет исходный контекст вызывающей стороны: только он
	// отличает завершение родителя от собственного deadline этой проверки.
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, dueCheckTimeout)
	defer cancel()

	lock := s.lockPass(ctx)
	if lock.err != nil {
		res.Reason = lockCaptureReason(parent, lock.reason, lock.err)
		if lock.hasReport {
			mergeDueCleanup(&res, lock.report)
		}
		return res, lock.err
	}
	if !lock.acquired {
		res.Skipped = true
		res.Reason = skipReason(lock.outcome)
		if lock.hasReport {
			mergeDueCleanup(&res, lock.report)
		}
		return res, nil
	}
	defer func() {
		// Страховка на всех путях ошибки. release идемпотентен и не
		// отправляет SQL повторно, поэтому успешный явный вызов ниже не
		// приводит к повторной разблокировке.
		mergeDueCleanup(&res, lock.release())
	}()

	res.Transitioned, err = s.transitionSpace(ctx, spaceID)
	if err != nil {
		return res, err
	}

	// Блокировки освобождаются до сигнала: разбуженный проход не должен
	// получить PurgeLockKey, занятый завершившимся HTTP-запросом. Условие —
	// подтверждённое освобождение без ошибки Close и исчерпания бюджета (§6.6).
	mergeDueCleanup(&res, lock.release())
	if res.Transitioned && !res.CleanupFailed {
		s.signalPurgeNeeded()
	}
	return res, nil
}

// compatibleCheckDue сохраняет прежнюю сигнатуру CheckDue. При подтверждённом
// переходе и неуспешном освобождении блокировок результат остаётся true, но
// возвращается ErrUnavailable: HTTP-слой игнорирует ошибку для ответа.
func compatibleCheckDue(result dueResult, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	if result.CleanupFailed {
		return result.Transitioned, ErrUnavailable
	}
	return result.Transitioned, nil
}

func mergeDueCleanup(result *dueResult, report LockReport) {
	if report.OK && report.CloseError == nil && !report.BudgetExhausted {
		return
	}
	result.CleanupFailed = true
	if result.CleanupReason == "" {
		if reason := cleanupReason(report); reason != "" {
			result.CleanupReason = reason
		}
	}
	if result.CleanupErr == nil {
		result.CleanupErr = report.CleanupError()
	}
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
		return false, permanentData("у пространства нет срока очистки")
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
			return false, permanentData("манифест S3 не стабилизировался")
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
			return 0, storageUnavailable(err, "перечисление объектов не выполнено")
		}
		for _, item := range items {
			keys[item.Key] = struct{}{}
		}
	}

	inserted := 0
	for key := range keys {
		if !validObjectKey(key, s.options.ObjectPrefix, allowed) {
			return 0, permanentData("ключ манифеста вне пространства")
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
				return permanentData("ключ объекта вне пространства")
			}
			deleteCtx, cancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
			err := s.objects.DeleteObject(deleteCtx, key)
			cancel()
			if err != nil {
				if firstErr == nil {
					firstErr = storageUnavailable(err, "удаление объекта не выполнено")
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
		return false, permanentData("манифест S3 не завершён")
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
