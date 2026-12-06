// Package spacedeletion реализует жизненный цикл удаления семейного
// пространства: запуск владельцем, отмену до очистки, плановую дату очистки,
// durable-переход в purging и идемпотентную очистку PostgreSQL и S3.
//
// Состояния: active → pending_deletion → purging → purged. Переход в purging
// фиксируется отдельной транзакцией до первого разрушительного действия;
// очистка продолжается после сбоя и перезапуска процесса. S3-объекты
// перечисляются в purge_objects до удаления, отсутствующий объект считается
// успешным исходом, а произвольный ключ вне пространства удалить нельзя.
package spacedeletion

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/notification"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

const (
	// MinRetention — минимальный срок между запуском удаления и очисткой.
	MinRetention = 720 * time.Hour

	// Состояния пространства, которые различает этот пакет.
	stateActive          = "active"
	statePendingDeletion = "pending_deletion"
	statePurging         = "purging"
	statePurged          = "purged"

	// DefaultInterval — период фонового планировщика.
	DefaultInterval = 5 * time.Minute
	// DefaultPassTimeout ограничивает один проход планировщика по всем
	// пространствам: следующий тик продолжит незавершённую работу.
	DefaultPassTimeout = 2 * time.Minute
	// DefaultS3OperationTimeout ограничивает одну операцию перечисления или
	// удаления объекта.
	DefaultS3OperationTimeout = 60 * time.Second
	// DefaultBatchSize ограничивает число ключей, обрабатываемых за пачку.
	DefaultBatchSize = 100
	// DefaultObjectPrefix — приватный префикс артефактов экспорта.
	DefaultObjectPrefix = "exports/"
	// dueCheckTimeout ограничивает проверку срока при запросе: она только
	// фиксирует переход в purging и не выполняет очистку S3.
	dueCheckTimeout = 5 * time.Second

	// PurgeLockKey сериализует очистку между экземплярами Core API. Один ключ
	// используется очисткой пространства и очисткой аккаунтов: транзакции
	// удаляют членства и аккаунты в разном порядке, поэтому параллельные
	// проходы могли бы образовать взаимоблокировку.
	PurgeLockKey int64 = 0x46535055524745 // "FSPURGE"
	// manifestAttempts ограничивает повторное перечисление после удаления:
	// во время purging новый экспорт создать нельзя, поэтому лишний цикл
	// означает ошибку, а не норму.
	manifestAttempts = 3
)

var (
	// ErrNotOwner — действие доступно только текущему владельцу.
	ErrNotOwner = errors.New("действие доступно только текущему владельцу")
	// ErrInvalidPassword — повторное подтверждение пароля не совпало.
	ErrInvalidPassword = errors.New("неверный пароль")
	// ErrNotActive — пространство не в состоянии active.
	ErrNotActive = errors.New("пространство неактивно")
	// ErrNotPending — удаление ещё не запущено.
	ErrNotPending = errors.New("удаление не запущено")
	// ErrIrreversible — очистка уже началась; отмена невозможна.
	ErrIrreversible = errors.New("удаление необратимо")
	// ErrUnavailable — отказ PostgreSQL или хранилища без секретов в тексте.
	ErrUnavailable = errors.New("удаление временно недоступно")
)

// Actor — проверенная сессия, от имени которой выполняется операция.
type Actor struct {
	AccountID    string
	MembershipID string
	SpaceID      string
}

// Deletion — состояние удаления пространства. Время всегда в UTC.
type Deletion struct {
	State             string
	DeletionStartedAt *time.Time
	PurgeNotBefore    *time.Time
	PurgeEffectiveAt  *time.Time
	PurgeStartedAt    *time.Time
	PurgedAt          *time.Time
}

// Options — пределы планировщика и очистки. Нулевые поля заменяются
// значениями по умолчанию; ObjectPrefix существует для изоляции тестовых
// схем в общем бакете.
type Options struct {
	Interval           time.Duration
	PassTimeout        time.Duration
	S3OperationTimeout time.Duration
	BatchSize          int
	ObjectPrefix       string
}

// DefaultOptions возвращает принятые пределы раздела 8.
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

// Service выполняет переходы состояний и очистку против PostgreSQL и S3.
type Service struct {
	pool    *pgxpool.Pool
	objects ObjectStore
	now     func() time.Time
	options Options

	// wake — локальный неблокирующий сигнал планировщику о новом durable-
	// переходе в purging. Ёмкость 1 объединяет повторные сигналы; канал
	// создаётся в конструкторе и не закрывается, поэтому отправитель не
	// может заблокироваться или запаниковать на закрытом канале.
	wake chan struct{}

	// acquireGuard — тестовая граница захвата advisory-блокировок. В
	// production используется pgadvisory.Acquire через acquireGuardDefault.
	// Возвращаемая функция освобождения соответствует терминальному
	// ReleaseReport Guard и позволяет проверить адаптер без второго
	// production-механизма.
	acquireGuard func(context.Context) (pgadvisory.AcquireResult, lockRelease)

	// passSteps — внутренняя тестовая граница шагов прохода. В production
	// nil и используются реальные методы Service; публичный API не меняется.
	passSteps *passSteps
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool, objects ObjectStore) *Service {
	return NewWithClock(pool, objects, time.Now)
}

// NewWithClock создаёт сервис с заданными часами: срок 720 часов и плановая
// дата очистки проверяются контролируемо, без реального ожидания.
func NewWithClock(pool *pgxpool.Pool, objects ObjectStore, now func() time.Time) *Service {
	return NewWithOptions(pool, objects, now, DefaultOptions())
}

// NewWithOptions создаёт сервис с явными пределами выполнения.
func NewWithOptions(pool *pgxpool.Pool, objects ObjectStore, now func() time.Time,
	options Options,
) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		pool:    pool,
		objects: objects,
		now:     now,
		options: options.normalized(),
		wake:    make(chan struct{}, 1),
	}
}

// signalPurgeNeeded сообщает планировщику, что появилась работа по очистке.
// Отправка неблокирующая: если сигнал уже ожидает, повторный отбрасывается.
// Метод не принимает контекст и не создаёт горутин; условие отправки —
// подтверждённый COMMIT и освобождение advisory-блокировок — определяет
// вызывающая сторона.
func (s *Service) signalPurgeNeeded() {
	select {
	case s.wake <- struct{}{}:
	default: // сигнал уже ожидает; повторный не нужен
	}
}

// Now возвращает текущее время сервиса в UTC с точностью PostgreSQL.
func (s *Service) Now() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// EffectiveAt вычисляет плановую дату очистки:
//
//	purge_effective_at = max(purge_not_before, lastRequiredAuthorityEnd)
//
// lastRequiredAuthorityEnd — последний срок экспортных полномочий аккаунтов
// этого пространства (срок очистки завершённого членства или уже созданного
// артефакта). Значение никогда не раньше purge_not_before; сроки личных данных
// аккаунтов при этом не меняются.
func EffectiveAt(purgeNotBefore time.Time, lastRequiredAuthorityEnd *time.Time) time.Time {
	effective := purgeNotBefore.UTC()
	if lastRequiredAuthorityEnd != nil && lastRequiredAuthorityEnd.After(effective) {
		effective = lastRequiredAuthorityEnd.UTC()
	}
	return effective.Truncate(time.Microsecond)
}

// Start запускает удаление пространства владельцем. В одной транзакции
// блокируется пространство, повторно проверяются владелец, пароль и состояние,
// отзываются активные приглашения и pending-передача, пространство переходит в
// pending_deletion, фиксируются deletion_started_at, purge_not_before и
// purge_effective_at, участники получают уведомление.
//
// Порядок блокировок space → account → membership совпадает с передачей
// владения; строка пространства блокируется FOR NO KEY UPDATE, поэтому
// вставка уведомления (KEY SHARE по внешнему ключу) не даёт взаимоблокировки
// со сменой пароля.
func (s *Service) Start(ctx context.Context, actor Actor, secret string) (Deletion, error) {
	verifiedHash, err := s.verifyPassword(ctx, actor.AccountID, secret)
	if err != nil {
		return Deletion{}, err
	}

	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		spaceState        string
		ownerMembershipID string
	)
	err = tx.QueryRow(ctx, `
		SELECT state, coalesce(owner_membership_id::text, '')
		FROM spaces
		WHERE id = $1
		FOR NO KEY UPDATE`,
		actor.SpaceID,
	).Scan(&spaceState, &ownerMembershipID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if err := requireOwnedSpace(spaceState, ownerMembershipID, actor.MembershipID); err != nil {
		return Deletion{}, err
	}

	// Пароль сверяется под блокировкой аккаунта: конкурентная смена пароля
	// либо ждёт здесь, либо уже изменила хеш, и запуск отклоняется.
	var (
		currentHash  []byte
		accountState string
	)
	err = tx.QueryRow(ctx, `
		SELECT password_hash, state
		FROM accounts
		WHERE id = $1
		FOR SHARE`,
		actor.AccountID,
	).Scan(&currentHash, &accountState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if accountState != "active" || !bytes.Equal(currentHash, verifiedHash) {
		return Deletion{}, ErrInvalidPassword
	}

	var (
		membershipAccount string
		membershipState   string
	)
	err = tx.QueryRow(ctx, `
		SELECT account_id::text, state
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR SHARE`,
		actor.MembershipID, actor.SpaceID,
	).Scan(&membershipAccount, &membershipState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if membershipState != "active" || membershipAccount != actor.AccountID {
		return Deletion{}, ErrNotOwner
	}

	// Активные приглашения отзываются: после запуска удаления активация
	// запрещена, а отмена не должна возвращать старую ссылку в оборот.
	if _, err := tx.Exec(ctx, `
		UPDATE invitations
		SET state = 'revoked', revoked_at = $2
		WHERE space_id = $1 AND state = 'active'`,
		actor.SpaceID, now,
	); err != nil {
		return Deletion{}, unavailable(err)
	}

	// Незавершённая передача отменяется той же транзакцией: пространство не
	// может одновременно удаляться и оставаться доступным для подтверждения
	// смены владельца.
	if _, err := tx.Exec(ctx, `
		UPDATE ownership_transfers
		SET state = 'cancelled'
		WHERE space_id = $1 AND state = 'pending'`,
		actor.SpaceID,
	); err != nil {
		return Deletion{}, unavailable(err)
	}

	lastAuthority, err := lastRequiredAuthorityEnd(ctx, tx, actor.SpaceID)
	if err != nil {
		return Deletion{}, err
	}
	purgeNotBefore := now.Add(MinRetention)
	purgeEffectiveAt := EffectiveAt(purgeNotBefore, lastAuthority)

	tag, err := tx.Exec(ctx, `
		UPDATE spaces
		SET state = 'pending_deletion',
		    deletion_started_at = $2,
		    purge_not_before = $3,
		    purge_effective_at = $4
		WHERE id = $1 AND state = 'active'`,
		actor.SpaceID, now, purgeNotBefore, purgeEffectiveAt,
	)
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Deletion{}, ErrNotActive
	}

	if err := notifyActiveParticipants(ctx, tx, actor.SpaceID,
		notification.KindSpaceDeletionStarted, map[string]any{
			"purge_effective_at": purgeEffectiveAt.Format(time.RFC3339Nano),
		}, now); err != nil {
		return Deletion{}, err
	}

	if err := insertAudit(ctx, tx, now, "space_deletion_started", actor.SpaceID,
		actor.MembershipID, "success",
		fmt.Sprintf(`{"purge_days":%d}`, int(MinRetention/time.Hour))); err != nil {
		return Deletion{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Deletion{}, unavailable(err)
	}

	return Deletion{
		State:             statePendingDeletion,
		DeletionStartedAt: &now,
		PurgeNotBefore:    &purgeNotBefore,
		PurgeEffectiveAt:  &purgeEffectiveAt,
	}, nil
}

// Cancel отменяет удаление до начала очистки. Успешная отмена возвращает
// пространство в active; очищенные аккаунты, прежние сессии и приглашения не
// восстанавливаются. После перехода в purging отмена отклоняется. Владелец
// повторно подтверждает пароль: отмена возвращает доступ к общим данным, а не
// только отзывает собственное действие.
func (s *Service) Cancel(ctx context.Context, actor Actor, secret string) (Deletion, error) {
	verifiedHash, err := s.verifyPassword(ctx, actor.AccountID, secret)
	if err != nil {
		return Deletion{}, err
	}

	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		spaceState        string
		ownerMembershipID string
	)
	err = tx.QueryRow(ctx, `
		SELECT state, coalesce(owner_membership_id::text, '')
		FROM spaces
		WHERE id = $1
		FOR NO KEY UPDATE`,
		actor.SpaceID,
	).Scan(&spaceState, &ownerMembershipID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if spaceState == statePurging || spaceState == statePurged {
		return Deletion{}, ErrIrreversible
	}
	if ownerMembershipID != actor.MembershipID {
		return Deletion{}, ErrNotOwner
	}
	if spaceState != statePendingDeletion {
		return Deletion{}, ErrNotPending
	}

	// Пароль сверяется под блокировкой аккаунта: конкурентная смена пароля
	// либо ждёт здесь, либо уже изменила хеш, и отмена отклоняется.
	var (
		currentHash  []byte
		accountState string
	)
	err = tx.QueryRow(ctx, `
		SELECT password_hash, state
		FROM accounts
		WHERE id = $1
		FOR SHARE`,
		actor.AccountID,
	).Scan(&currentHash, &accountState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if accountState != "active" || !bytes.Equal(currentHash, verifiedHash) {
		return Deletion{}, ErrInvalidPassword
	}

	var membershipAccount string
	err = tx.QueryRow(ctx, `
		SELECT account_id::text
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR SHARE`,
		actor.MembershipID, actor.SpaceID,
	).Scan(&membershipAccount)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if membershipAccount != actor.AccountID {
		return Deletion{}, ErrNotOwner
	}

	tag, err := tx.Exec(ctx, `
		UPDATE spaces
		SET state = 'active',
		    deletion_started_at = NULL,
		    purge_not_before = NULL,
		    purge_effective_at = NULL
		WHERE id = $1 AND state = 'pending_deletion'`,
		actor.SpaceID,
	)
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Deletion{}, ErrNotPending
	}

	if err := notifyActiveParticipants(ctx, tx, actor.SpaceID,
		notification.KindSpaceDeletionCancelled, map[string]any{
			"reason": "cancelled",
		}, now); err != nil {
		return Deletion{}, err
	}
	if err := insertAudit(ctx, tx, now, "space_deletion_cancelled", actor.SpaceID,
		actor.MembershipID, "success", `{"reason":"cancelled"}`); err != nil {
		return Deletion{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Deletion{}, unavailable(err)
	}
	return Deletion{State: stateActive}, nil
}

// Status читает состояние удаления пространства текущего участника. Чужое
// пространство не запрашивается: идентификатор берётся из серверной сессии.
func (s *Service) Status(ctx context.Context, actor Actor) (Deletion, error) {
	if actor.SpaceID == "" || actor.MembershipID == "" {
		return Deletion{}, ErrNotOwner
	}

	var (
		value             Deletion
		deletionStartedAt *time.Time
		purgeNotBefore    *time.Time
		purgeEffectiveAt  *time.Time
		purgeStartedAt    *time.Time
		purgedAt          *time.Time
	)
	err := s.pool.QueryRow(ctx, `
		SELECT state, deletion_started_at, purge_not_before, purge_effective_at,
		       purge_started_at, purged_at
		FROM spaces
		WHERE id = $1`,
		actor.SpaceID,
	).Scan(&value.State, &deletionStartedAt, &purgeNotBefore, &purgeEffectiveAt,
		&purgeStartedAt, &purgedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deletion{}, ErrNotOwner
	}
	if err != nil {
		return Deletion{}, unavailable(err)
	}
	if value.State == statePurged {
		// Очищенное пространство не обслуживает сессии участников.
		return Deletion{}, ErrIrreversible
	}
	value.DeletionStartedAt = utcPointer(deletionStartedAt)
	value.PurgeNotBefore = utcPointer(purgeNotBefore)
	value.PurgeEffectiveAt = utcPointer(purgeEffectiveAt)
	value.PurgeStartedAt = utcPointer(purgeStartedAt)
	value.PurgedAt = utcPointer(purgedAt)
	return value, nil
}

func requireOwnedSpace(spaceState, ownerMembershipID, membershipID string) error {
	switch spaceState {
	case stateActive:
	case statePendingDeletion:
		return ErrNotActive
	case statePurging, statePurged:
		return ErrIrreversible
	default:
		return ErrNotActive
	}
	if ownerMembershipID != membershipID {
		return ErrNotOwner
	}
	return nil
}

// lastRequiredAuthorityEnd возвращает последний необходимый срок экспортных
// полномочий аккаунтов пространства: срок очистки завершённых членств и срок
// уже созданных артефактов. Значения берутся из PostgreSQL, поэтому отмена
// или повторный расчёт не продлевают хранение личных данных.
func lastRequiredAuthorityEnd(ctx context.Context, tx pgx.Tx, spaceID string) (*time.Time, error) {
	var value *time.Time
	err := tx.QueryRow(ctx, `
		SELECT max(deadline)
		FROM (
			SELECT max(purge_due_at) AS deadline
			FROM memberships
			WHERE space_id = $1 AND state = 'ended'
			UNION ALL
			SELECT max(ea.expires_at) AS deadline
			FROM export_artifacts ea
			JOIN memberships m ON m.account_id = ea.account_id
			WHERE m.space_id = $1
		) AS deadlines`,
		spaceID,
	).Scan(&value)
	if err != nil {
		return nil, unavailable(err)
	}
	return value, nil
}

// notifyActiveParticipants записывает уведомление каждому действующему
// участнику пространства в транзакции вызывающей стороны.
func notifyActiveParticipants(ctx context.Context, tx pgx.Tx, spaceID, kind string,
	payload map[string]any, at time.Time,
) error {
	rows, err := tx.Query(ctx, `
		SELECT a.id::text
		FROM memberships m
		JOIN accounts a ON a.id = m.account_id
		WHERE m.space_id = $1 AND m.state = 'active' AND a.state = 'active'
		ORDER BY m.slot`,
		spaceID,
	)
	if err != nil {
		return unavailable(err)
	}
	defer rows.Close()

	accountIDs := make([]string, 0, 2)
	for rows.Next() {
		var accountID string
		if err := rows.Scan(&accountID); err != nil {
			return unavailable(err)
		}
		accountIDs = append(accountIDs, accountID)
	}
	if err := rows.Err(); err != nil {
		return unavailable(err)
	}
	for _, accountID := range accountIDs {
		if err := notification.Insert(ctx, tx, accountID, spaceID, kind, payload, at); err != nil {
			return unavailable(err)
		}
	}
	return nil
}

func (s *Service) verifyPassword(ctx context.Context, accountID, secret string) ([]byte, error) {
	if secret == "" {
		return nil, ErrInvalidPassword
	}
	var storedHash []byte
	err := s.pool.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1`, accountID,
	).Scan(&storedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidPassword
	}
	if err != nil {
		return nil, unavailable(err)
	}
	ok, err := password.Verify(secret, storedHash)
	if err != nil || !ok {
		return nil, ErrInvalidPassword
	}
	return storedHash, nil
}

func insertAudit(ctx context.Context, tx pgx.Tx, at time.Time, event, spaceID,
	actorMembershipID, outcome, metadata string,
) error {
	var actor any
	if actorMembershipID != "" {
		actor = actorMembershipID
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events
			(at, event, space_id, actor_membership_id, outcome, metadata)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)`,
		at, event, spaceID, actor, outcome, metadata,
	)
	if err != nil {
		return unavailable(err)
	}
	return nil
}

func utcPointer(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}

func unavailable(err error) error {
	if err == nil {
		return ErrUnavailable
	}
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	if typedPostgres(err) {
		// Типизированная причина сохраняется для errors.As и классификации по
		// SQLSTATE, но безопасное сообщение не содержит исходного текста.
		return postgresUnavailable(err)
	}
	if errors.Is(err, errLockManagement) {
		return fmt.Errorf("%w: %w", ErrUnavailable, &safeCause{
			message: "ошибка управления advisory-блокировками",
			cause:   err,
		})
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, errPermanentData) || errors.Is(err, errIncompleteWork) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return ErrUnavailable
}
