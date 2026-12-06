// Package accountpurge очищает аккаунт после выхода или исключения по сроку
// 720 часов.
//
// Проход выбирает accounts.state = 'pending_deletion' AND purge_due_at <= now,
// удаляет объекты экспорта аккаунта из S3 и одной транзакцией удаляет данные
// доступа, завершённые членства и строку аккаунта. Доменных публикаций этапа 2
// нет: обезличивание авторства обеспечивает контракт author_id
// ON DELETE SET NULL, проверяемый на временной таблице (задача 9.2).
//
// Очистка аккаунта и очистка пространства используют одну advisory-блокировку
// прохода. Проходы не переплетаются, поэтому их порядок захвата строк не может
// образовать взаимоблокировку; выигравший проход выполняется, второй
// пропускается до следующего тика.
package accountpurge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	// DefaultInterval — период фонового планировщика.
	DefaultInterval = 5 * time.Minute
	// DefaultPassTimeout ограничивает один проход: следующий тик продолжит
	// незавершённую очистку.
	DefaultPassTimeout = 2 * time.Minute
	// DefaultS3OperationTimeout ограничивает одно перечисление или удаление
	// объекта.
	DefaultS3OperationTimeout = 60 * time.Second
	// DefaultBatchSize ограничивает число аккаунтов, обрабатываемых за проход.
	// В этапе 2 аккаунтов не больше двух; предел защищает от неограниченной
	// работы при аномальном состоянии данных.
	DefaultBatchSize = 50
	// DefaultObjectPrefix — приватный префикс артефактов экспорта.
	DefaultObjectPrefix = "exports/"
)

var (
	// ErrUnavailable — отказ PostgreSQL или хранилища без секретов в тексте.
	ErrUnavailable = errors.New("очистка аккаунтов временно недоступна")
)

// ObjectStore — минимальный контракт хранилища, нужный очистке. Production-
// клиент storage.Client реализует его без адаптера.
type ObjectStore interface {
	ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error)
	DeleteObject(ctx context.Context, key string) error
}

// Options — пределы планировщика и очистки. Нулевые поля заменяются
// значениями по умолчанию; ObjectPrefix существует для изоляции тестовых схем
// в общем бакете.
type Options struct {
	Interval           time.Duration
	PassTimeout        time.Duration
	S3OperationTimeout time.Duration
	BatchSize          int
	ObjectPrefix       string
}

// DefaultOptions возвращает принятые пределы.
func DefaultOptions() Options {
	return Options{
		Interval:           DefaultInterval,
		PassTimeout:        DefaultPassTimeout,
		S3OperationTimeout: DefaultS3OperationTimeout,
		BatchSize:          DefaultBatchSize,
		ObjectPrefix:       DefaultObjectPrefix,
	}
}

func (o Options) normalized() Options {
	defaults := DefaultOptions()
	if o.Interval <= 0 {
		o.Interval = defaults.Interval
	}
	if o.PassTimeout <= 0 {
		o.PassTimeout = defaults.PassTimeout
	}
	if o.S3OperationTimeout <= 0 {
		o.S3OperationTimeout = defaults.S3OperationTimeout
	}
	if o.BatchSize <= 0 {
		o.BatchSize = defaults.BatchSize
	}
	if o.ObjectPrefix == "" {
		o.ObjectPrefix = defaults.ObjectPrefix
	}
	if o.ObjectPrefix[len(o.ObjectPrefix)-1] != '/' {
		o.ObjectPrefix += "/"
	}
	return o
}

// Service выполняет очистку аккаунтов против PostgreSQL и S3.
type Service struct {
	pool    *pgxpool.Pool
	objects ObjectStore
	now     func() time.Time
	options Options

	// acquireGuard и steps — тестовые точки подстановки. В production они
	// равны nil, поэтому используются pgadvisory.Acquire и реальные запросы;
	// подстановка позволяет проверить фактический путь ProcessDue без второго
	// механизма управления блокировками.
	acquireGuard guardAcquire
	steps        *passSteps
}

// passSteps — внутренняя тестовая граница шагов прохода. В production nil,
// поэтому используются реальные dueAccountIDs и purgeAccount.
type passSteps struct {
	due   func(context.Context) ([]string, error)
	purge func(context.Context, string) (bool, error)
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool, objects ObjectStore) *Service {
	return NewWithOptions(pool, objects, time.Now, DefaultOptions())
}

// NewWithOptions создаёт сервис с заданными часами и пределами: срок 720 часов
// проверяется контролируемо, без реального ожидания.
func NewWithOptions(pool *pgxpool.Pool, objects ObjectStore, now func() time.Time,
	options Options,
) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, objects: objects, now: now, options: options.normalized()}
}

// Now возвращает текущее время сервиса в UTC с точностью PostgreSQL.
func (s *Service) Now() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// Run запускает планировщик: первый проход выполняется сразу при старте (это
// продолжает очистку после перезапуска), далее — каждые Interval. После
// отмены родительского контекста новый проход не начинается.
func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	pass := func() {
		purged, err := s.ProcessDue(ctx, logger)
		if err != nil {
			logSafe(logger, "проход очистки аккаунтов не выполнен", accountpurgeReason(err))
			return
		}
		if purged > 0 && logger != nil {
			logger.Info("аккаунты очищены", "count", purged)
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

// ProcessDue выполняет один проход по аккаунтам, срок которых наступил.
// Проходы разных экземпляров сериализуются advisory-блокировками; без
// блокировки проход пропускается.
//
// Сбой одного аккаунта не прерывает остальные: ошибки собираются, очистка
// следующего аккаунта продолжается. Результат терминального освобождения
// блокировок не теряется: если основная работа завершилась успешно, а cleanup
// неуспешен, возвращается безопасная ошибка; если основная работа уже
// завершилась ошибкой, обе причины сохраняются через errors.Join, а число
// очищенных аккаунтов не обнуляется.
func (s *Service) ProcessDue(ctx context.Context, logger *slog.Logger) (purged int, err error) {
	if !s.passReady() {
		return 0, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.PassTimeout)
	defer cancel()

	lock := s.lockPass(ctx)
	if lock.err != nil {
		return 0, lock.err
	}
	if !lock.acquired {
		return 0, nil
	}
	defer func() {
		// Освобождение выполняется на собственном контексте Guard и не
		// прерывается отменой родителя. Отчёт обрабатывается явно: defer не
		// должен скрывать ошибку cleanup.
		if cleanupErr := lock.release().cleanupError(); cleanupErr != nil {
			if err == nil {
				err = cleanupErr
			} else {
				err = errors.Join(err, cleanupErr)
			}
		}
	}()

	dueIDs, err := s.dueAccountIDs(ctx)
	if err != nil {
		return 0, err
	}

	purged = 0
	for _, accountID := range dueIDs {
		removed, purgeErr := s.purgeAccount(ctx, accountID)
		if purgeErr != nil {
			// Идентификатор аккаунта и текст ошибки не журналируются:
			// сводка прохода с безопасной категорией пишется в Run.
			if err == nil {
				err = purgeErr
			}
			continue
		}
		if removed {
			purged++
		}
	}
	return purged, err
}

// lockPass берёт общие с очисткой пространства advisory-блокировки через
// принятый pgadvisory.Guard. Guard единолично владеет выделенным соединением и
// освобождает ключи в обратном порядке. acquired == false без ошибки означает
// доказанную занятость ключа: проход пропускается, как и прежде.
func (s *Service) lockPass(ctx context.Context) lockCapture {
	acquire := s.acquireGuard
	if acquire == nil {
		acquire = s.acquireGuardDefault
	}
	result, release := acquire(ctx)
	return adaptAcquireResult(result, release)
}

// passReady сообщает, что у сервиса есть всё для прохода: реальные PostgreSQL
// и S3 либо полный набор тестовых подстановок (шаги и источник захвата).
func (s *Service) passReady() bool {
	if s.steps != nil && s.acquireGuard != nil {
		return true
	}
	return s.pool != nil && s.objects != nil
}

// dueAccountIDs выбирает аккаунты, срок очистки которых наступил. Время
// передаётся параметром из часов сервиса: тестовое время управляемо, а
// системные часы и время PostgreSQL не меняются.
func (s *Service) dueAccountIDs(ctx context.Context) ([]string, error) {
	if s.steps != nil && s.steps.due != nil {
		return s.steps.due(ctx)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text
		FROM accounts
		WHERE state = 'pending_deletion'
		  AND purge_due_at IS NOT NULL
		  AND purge_due_at <= $1
		ORDER BY purge_due_at, id
		LIMIT $2`,
		s.Now(), s.options.BatchSize,
	)
	if err != nil {
		return nil, unavailable(err)
	}
	defer rows.Close()

	ids := make([]string, 0, 2)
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

// purgeAccount удаляет объекты экспорта аккаунта и затем одной транзакцией —
// его строки PostgreSQL. S3 удаляется первым: каскадное удаление строки
// export_artifacts не является удалением объекта, а манифест ключей живёт в
// строках до COMMIT, поэтому сбой между шагами не теряет ключи и повтор
// продолжает очистку.
func (s *Service) purgeAccount(ctx context.Context, accountID string) (bool, error) {
	if s.steps != nil && s.steps.purge != nil {
		return s.steps.purge(ctx, accountID)
	}
	// Активное членство означает нарушенный инвариант. Проверка выполняется до
	// первого удаления объекта S3, чтобы ошибочное состояние данных не
	// уничтожило артефакты действующего аккаунта; транзакция повторяет
	// проверку под блокировкой строки аккаунта.
	active, err := s.hasActiveMembership(ctx, accountID)
	if err != nil {
		return false, err
	}
	if active {
		return false, fmt.Errorf("%w: у аккаунта осталось активное членство", ErrUnavailable)
	}

	keys, err := s.objectKeys(ctx, accountID)
	if err != nil {
		return false, err
	}
	for _, key := range keys {
		if !validObjectKey(key, s.options.ObjectPrefix, accountID) {
			// Произвольный ключ не удаляется: очистка останавливается, аккаунт
			// остаётся для разбора.
			return false, fmt.Errorf("%w: ключ объекта вне префикса аккаунта", ErrUnavailable)
		}
	}
	for _, key := range keys {
		deleteCtx, cancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
		err := s.objects.DeleteObject(deleteCtx, key)
		cancel()
		if err != nil {
			// Отсутствующий объект уже считается успехом внутри клиента.
			return false, fmt.Errorf("%w: удаление объекта не выполнено", ErrUnavailable)
		}
	}

	return s.purgeRows(ctx, accountID, keys)
}

// objectKeys объединяет ключи артефактов из PostgreSQL и реальный листинг
// приватного префикса аккаунта. Листинг ловит объект, оставшийся без строки
// после прерванного создания; строки страхуют от пропуска при недоступном
// листинге (в этом случае проход завершается ошибкой и повторяется).
func (s *Service) objectKeys(ctx context.Context, accountID string) ([]string, error) {
	seen := make(map[string]struct{}, 4)

	rows, err := s.pool.Query(ctx,
		`SELECT object_key FROM export_artifacts WHERE account_id = $1`, accountID)
	if err != nil {
		return nil, unavailable(err)
	}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return nil, unavailable(err)
		}
		seen[key] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, unavailable(err)
	}

	listCtx, cancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
	items, err := s.objects.ListObjects(listCtx, s.options.ObjectPrefix+accountID+"/")
	cancel()
	if err != nil {
		return nil, fmt.Errorf("%w: перечисление объектов не выполнено", ErrUnavailable)
	}
	for _, item := range items {
		seen[item.Key] = struct{}{}
	}

	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

// hasActiveMembership проверяет инвариант «у очищаемого аккаунта нет активного
// членства» до разрушительных действий. Состояния членства ограничены
// active/ended, поэтому активное членство — единственное незавершённое.
func (s *Service) hasActiveMembership(ctx context.Context, accountID string) (bool, error) {
	var active bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM memberships WHERE account_id = $1 AND state = 'active')`,
		accountID,
	).Scan(&active); err != nil {
		return false, unavailable(err)
	}
	return active, nil
}

// purgeRows удаляет данные доступа, завершённые членства и аккаунт одной
// транзакцией. Повторный проход не находит строку и завершается успешно.
func (s *Service) purgeRows(ctx context.Context, accountID string, keys []string) (bool, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		state       string
		dueAt       *time.Time
		login       string
		displayName string
	)
	err = tx.QueryRow(ctx, `
		SELECT state, purge_due_at, login, display_name
		FROM accounts
		WHERE id = $1
		FOR UPDATE`,
		accountID,
	).Scan(&state, &dueAt, &login, &displayName)
	if errors.Is(err, pgx.ErrNoRows) {
		// Аккаунт уже очищен другим проходом или удалён вместе с пространством.
		return false, nil
	}
	if err != nil {
		return false, unavailable(err)
	}
	if state != "pending_deletion" || dueAt == nil || now.Before(*dueAt) {
		return false, nil
	}

	// Событие окончания членства этого аккаунта удаляется досрочно: в
	// пространстве на двух участников роль, время и причина прямо указывают на
	// человека даже после обнуления ссылки. Собственный выход опознаётся по
	// actor_membership_id и не зависит от совпадения времени; исключение
	// записано от лица владельца, поэтому опознаётся по пространству и точному
	// ended_at, который слой записи берёт из той же переменной. Остальные
	// события сохраняют только ролевой контекст и ограничены сроком 90 суток.
	if _, err := tx.Exec(ctx, `
		DELETE FROM audit_events a
		USING memberships m
		WHERE m.account_id = $1
		  AND a.space_id = m.space_id
		  AND a.event = 'membership_ended'
		  AND (
			(a.outcome = 'left' AND a.actor_membership_id = m.id)
			OR (a.outcome = 'excluded' AND a.at = m.ended_at)
		  )`,
		accountID,
	); err != nil {
		return false, unavailable(err)
	}

	// Строки, записанные до строгого allowlist, могли содержать логин, имя,
	// account_id или id членства в metadata. Такие события удаляются целиком:
	// обезличить значение, не зная его смысла, нельзя.
	if _, err := tx.Exec(ctx, `
		DELETE FROM audit_events a
		USING memberships m
		WHERE m.account_id = $1
		  AND a.space_id = m.space_id
		  AND a.metadata IS NOT NULL
		  AND (
			(length($2) > 0 AND position(lower($2) in lower(a.metadata::text)) > 0)
			OR (length($3) > 0 AND position(lower($3) in lower(a.metadata::text)) > 0)
			OR position($1::text in a.metadata::text) > 0
			OR EXISTS (
				SELECT 1 FROM memberships mm
				WHERE mm.account_id = $1
				  AND position(mm.id::text in a.metadata::text) > 0
			)
		  )`,
		accountID, login, displayName,
	); err != nil {
		return false, unavailable(err)
	}

	// Персональные ссылки аудита обнуляются до удаления членств. Внешний ключ
	// сделал бы это сам, но контракт 9.1 требует явного обнуления.
	if _, err := tx.Exec(ctx, `
		UPDATE audit_events
		SET actor_membership_id = NULL
		WHERE actor_membership_id IN (
			SELECT id FROM memberships WHERE account_id = $1
		)`,
		accountID,
	); err != nil {
		return false, unavailable(err)
	}

	for _, statement := range []string{
		`DELETE FROM sessions WHERE account_id = $1`,
		`DELETE FROM recovery_codes WHERE account_id = $1`,
		`DELETE FROM recovery_grants WHERE account_id = $1`,
		`DELETE FROM notifications WHERE account_id = $1`,
		`DELETE FROM export_artifacts WHERE account_id = $1`,
	} {
		if _, err := tx.Exec(ctx, statement, accountID); err != nil {
			return false, unavailable(err)
		}
	}

	// Ключи, удалённые из S3, убираются из манифеста очистки пространства:
	// иначе проход пространства попытался бы удалить объект аккаунта, которого
	// уже нет в членствах, и остановился бы на проверке границы.
	if len(keys) > 0 {
		if _, err := tx.Exec(ctx, `
			DELETE FROM purge_objects po
			USING memberships m
			WHERE m.account_id = $1
			  AND po.space_id = m.space_id
			  AND po.object_key = ANY($2)`,
			accountID, keys,
		); err != nil {
			return false, unavailable(err)
		}
	}

	// Завершённые членства удаляются; активное членство означает нарушенный
	// инвариант и останавливает очистку до разбора, а не удаляется молча.
	if _, err := tx.Exec(ctx,
		`DELETE FROM memberships WHERE account_id = $1 AND state = 'ended'`, accountID,
	); err != nil {
		return false, unavailable(err)
	}
	var remaining int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM memberships WHERE account_id = $1`, accountID,
	).Scan(&remaining); err != nil {
		return false, unavailable(err)
	}
	if remaining != 0 {
		return false, fmt.Errorf("%w: у аккаунта осталось активное членство", ErrUnavailable)
	}

	tag, err := tx.Exec(ctx,
		`DELETE FROM accounts WHERE id = $1 AND state = 'pending_deletion'`, accountID)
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

// validObjectKey проверяет, что ключ принадлежит приватному префиксу именно
// этого аккаунта: <prefix><account_id>/<объект>. Чужой аккаунт, выход из
// префикса и пустые сегменты отклоняются.
func validObjectKey(key, prefix, accountID string) bool {
	if key == "" || len(key) > 1024 || !strings.HasPrefix(key, prefix) {
		return false
	}
	rest := key[len(prefix):]
	segment, name, ok := strings.Cut(rest, "/")
	if !ok || segment == "" || segment != accountID || name == "" {
		return false
	}
	if strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// logSafe пишет причину безопасной категорией: текст ошибки и идентификаторы
// аккаунтов в журнал не попадают. Пустая категория не превращается в пустое
// поле.
func logSafe(logger *slog.Logger, message, reason string) {
	if logger == nil || reason == "" {
		return
	}
	logger.Warn(message, "reason", reason)
}

// accountpurgeReason переводит ошибку прохода в закрытую безопасную категорию
// design §10.2 по типизированным признакам. Новая система событий для
// accountpurge не вводится: сохраняется прежнее сообщение с полем reason.
func accountpurgeReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "context_cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "pass_timeout"
	case errors.Is(err, pgadvisory.ErrUnlockFalse):
		return "advisory_unlock_false"
	case errors.Is(err, pgadvisory.ErrUnlockFailed):
		return "advisory_unlock_failed"
	case errors.Is(err, pgadvisory.ErrCleanupBudgetExhausted):
		return "advisory_cleanup_budget_exhausted"
	case errors.Is(err, pgadvisory.ErrCloseFailed):
		return "advisory_connection_close_failed"
	case errors.Is(err, errLockManagement):
		return "advisory_acquire_unknown"
	default:
		return "partial_failure"
	}
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}

var _ ObjectStore = (*storage.Client)(nil)
