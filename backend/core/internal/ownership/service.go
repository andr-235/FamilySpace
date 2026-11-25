package ownership

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/notification"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/session"
)

// Service выполняет передачу владения против PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool) *Service {
	return NewWithClock(pool, time.Now)
}

// NewWithClock создаёт сервис с заданными часами: срок 24 часа и граница
// просрочки проверяются контролируемо, без реального ожидания.
func NewWithClock(pool *pgxpool.Pool, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, now: now}
}

// Now возвращает текущее время сервиса в UTC с точностью PostgreSQL.
func (s *Service) Now() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// Initiate создаёт незавершённую передачу владения. В одной транзакции
// блокируется пространство, повторно проверяются владелец, его аккаунт и
// пароль, состояние пространства, отсутствие другой передачи и наличие
// второго активного членства; активные приглашения отзываются.
//
// Порядок блокировок space → account → transfer совпадает с подтверждением и
// отменой по паролю, поэтому конкурентные операции не образуют взаимоблокировку.
func (s *Service) Initiate(ctx context.Context, actor Actor, secret string) (Transfer, error) {
	verifiedHash, err := s.verifyPassword(ctx, actor.AccountID, secret)
	if err != nil {
		return Transfer{}, err
	}

	now := s.Now()
	expiresAt := now.Add(TTL)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Строка пространства — единая точка сериализации состава, передачи и
	// запуска удаления. Режим NO KEY UPDATE, а не UPDATE: вставка уведомления
	// берёт KEY SHARE по внешнему ключу space_id и не должна блокироваться этой
	// блокировкой, иначе смена пароля (account → transfer) даёт взаимоблокировку.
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
		return Transfer{}, ErrNotOwner
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return Transfer{}, ErrSpaceNotActive
	}

	// 2. Строка аккаунта блокируется до строки передачи. Смена пароля идёт в
	// том же порядке account → transfer, поэтому подтверждение не может
	// обойти уже начатую смену пароля.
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
		return Transfer{}, ErrNotOwner
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if accountState != accountActive || !bytes.Equal(currentHash, verifiedHash) {
		// Пароль изменился после проверки: передача не создаётся.
		return Transfer{}, ErrInvalidPassword
	}

	// 3. Членство и роль проверяются по PostgreSQL, а не по номеру слота.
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
		return Transfer{}, ErrNotOwner
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if membershipState != membershipActive || membershipAccount != actor.AccountID ||
		ownerMembershipID != actor.MembershipID {
		return Transfer{}, ErrNotOwner
	}

	// 4. Просроченная передача фиксируется как expired до проверки уникального
	// индекса: иначе она навсегда блокировала бы новую инициацию.
	if err := expirePendingLocked(ctx, tx, actor.SpaceID, now); err != nil {
		return Transfer{}, err
	}

	var pending bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM ownership_transfers
			WHERE space_id = $1 AND state = $2
		)`,
		actor.SpaceID, transferPending,
	).Scan(&pending); err != nil {
		return Transfer{}, unavailable(err)
	}
	if pending {
		return Transfer{}, ErrTransferPending
	}

	// 5. Целевой участник определяется запросом, а не утверждением клиента.
	var (
		targetMembershipID string
		targetAccountID    string
	)
	err = tx.QueryRow(ctx, `
		SELECT m.id::text, m.account_id::text
		FROM memberships m
		JOIN accounts a ON a.id = m.account_id
		WHERE m.space_id = $1 AND m.state = $2 AND m.id <> $3 AND a.state = 'active'
		ORDER BY m.slot
		LIMIT 1`,
		actor.SpaceID, membershipActive, actor.MembershipID,
	).Scan(&targetMembershipID, &targetAccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transfer{}, ErrNoTarget
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}

	// 6. Активные приглашения отзываются в той же транзакции.
	if _, err := tx.Exec(ctx, `
		UPDATE invitations
		SET state = 'revoked', revoked_at = $2
		WHERE space_id = $1 AND state = 'active'`,
		actor.SpaceID, now,
	); err != nil {
		return Transfer{}, unavailable(err)
	}

	var transferID string
	err = tx.QueryRow(ctx, `
		INSERT INTO ownership_transfers
			(space_id, from_membership_id, to_membership_id,
			 initiated_at, expires_at, state)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text`,
		actor.SpaceID, actor.MembershipID, targetMembershipID,
		now, expiresAt, transferPending,
	).Scan(&transferID)
	if err != nil {
		return Transfer{}, unavailable(err)
	}

	if err := notification.Insert(ctx, tx, targetAccountID, actor.SpaceID,
		notification.KindOwnershipTransferRequested,
		map[string]any{"expires_at": expiresAt.Format(time.RFC3339Nano)}, now); err != nil {
		return Transfer{}, unavailable(err)
	}
	if err := insertAudit(ctx, tx, now, "ownership_transfer_initiated",
		actor.SpaceID, actor.MembershipID, "success", `{"target":"second_member"}`); err != nil {
		return Transfer{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Transfer{}, unavailable(err)
	}
	return Transfer{
		ID:               transferID,
		FromMembershipID: actor.MembershipID,
		ToMembershipID:   targetMembershipID,
		InitiatedAt:      now,
		ExpiresAt:        expiresAt,
	}, nil
}

// Confirm подтверждает передачу целевым участником. В одной транзакции
// блокируются пространство и аккаунт подтверждающего, проверяются pending,
// срок, оба членства и текущий владелец, затем атомарно меняется
// spaces.owner_membership_id, передача становится confirmed, а сессии обоих
// аккаунтов отзываются. Новая сессия не выдаётся.
func (s *Service) Confirm(ctx context.Context, actor Actor, secret string) (Transfer, error) {
	verifiedHash, err := s.verifyPassword(ctx, actor.AccountID, secret)
	if err != nil {
		return Transfer{}, err
	}

	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Блокировка пространства сериализует подтверждение с запуском удаления
	// и другими изменениями состава. NO KEY UPDATE конфликтует с UPDATE
	// состояния пространства, но совместима с KEY SHARE внешнего ключа
	// уведомлений, поэтому не образует взаимоблокировку со сменой пароля.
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
		return Transfer{}, ErrTransferNotPending
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return Transfer{}, ErrSpaceNotActive
	}

	// 2. Незавершённая передача читается без блокировки только для того, чтобы
	// узнать оба членства. Окончательные значения перечитываются под FOR UPDATE
	// ниже, после блокировок в детерминированном порядке.
	var (
		transferID       string
		fromMembershipID string
		toMembershipID   string
		initiatedAt      time.Time
		expiresAt        time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, from_membership_id::text, to_membership_id::text,
		       initiated_at, expires_at
		FROM ownership_transfers
		WHERE space_id = $1 AND state = $2`,
		actor.SpaceID, transferPending,
	).Scan(&transferID, &fromMembershipID, &toMembershipID, &initiatedAt, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transfer{}, ErrTransferNotPending
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if toMembershipID != actor.MembershipID {
		return Transfer{}, ErrNotTarget
	}
	// Зафиксированные стороны нужны для сверки после повторного чтения под
	// блокировкой: новая передача с другим составом не должна использовать уже
	// проверенные аккаунты.
	plannedFrom := fromMembershipID
	plannedTo := toMembershipID

	// 3. Аккаунты блокируются до строк передачи в порядке возрастания id:
	// смена пароля блокирует account → transfer, поэтому подтверждение не
	// образует с ней взаимоблокировку. Пароль сверяется под блокировкой.
	fromAccountID, err := membershipAccountID(ctx, tx, fromMembershipID)
	if err != nil {
		return Transfer{}, err
	}
	toAccountID, err := membershipAccountID(ctx, tx, toMembershipID)
	if err != nil {
		return Transfer{}, err
	}
	if fromAccountID == toAccountID {
		return Transfer{}, ErrTransferConflict
	}
	accountIDs := []string{fromAccountID, toAccountID}
	if accountIDs[0] > accountIDs[1] {
		accountIDs[0], accountIDs[1] = accountIDs[1], accountIDs[0]
	}
	accountStates := make(map[string]string, 2)
	for _, accountID := range accountIDs {
		var (
			storedHash []byte
			state      string
		)
		err := tx.QueryRow(ctx, `
			SELECT password_hash, state
			FROM accounts
			WHERE id = $1
			FOR SHARE`,
			accountID,
		).Scan(&storedHash, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return Transfer{}, ErrTransferConflict
		}
		if err != nil {
			return Transfer{}, unavailable(err)
		}
		accountStates[accountID] = state
		if accountID == actor.AccountID && !bytes.Equal(storedHash, verifiedHash) {
			return Transfer{}, ErrInvalidPassword
		}
	}
	if accountStates[toAccountID] != accountActive {
		return Transfer{}, ErrNotTarget
	}
	if accountStates[fromAccountID] != accountActive {
		return Transfer{}, ErrTransferConflict
	}

	// 4. Оба исходных членства обязаны оставаться активными.
	var (
		fromState string
	)
	err = tx.QueryRow(ctx, `
		SELECT state
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR SHARE`,
		fromMembershipID, actor.SpaceID,
	).Scan(&fromState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transfer{}, ErrTransferConflict
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if fromState != membershipActive {
		return Transfer{}, ErrTransferConflict
	}

	var toState string
	err = tx.QueryRow(ctx, `
		SELECT state
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR SHARE`,
		actor.MembershipID, actor.SpaceID,
	).Scan(&toState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transfer{}, ErrNotTarget
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if toState != membershipActive {
		return Transfer{}, ErrTransferConflict
	}

	// 5. Передача перечитывается под блокировкой: отмена или новая передача,
	// выполненные между чтением и блокировкой, здесь обнаруживаются.
	err = tx.QueryRow(ctx, `
		SELECT id::text, from_membership_id::text, to_membership_id::text,
		       initiated_at, expires_at
		FROM ownership_transfers
		WHERE space_id = $1 AND state = $2
		FOR UPDATE`,
		actor.SpaceID, transferPending,
	).Scan(&transferID, &fromMembershipID, &toMembershipID, &initiatedAt, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transfer{}, ErrTransferNotPending
	}
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if fromMembershipID != plannedFrom || toMembershipID != plannedTo {
		return Transfer{}, ErrTransferConflict
	}
	if toMembershipID != actor.MembershipID {
		return Transfer{}, ErrNotTarget
	}
	if !now.Before(expiresAt) {
		if _, err := tx.Exec(ctx, `
			UPDATE ownership_transfers
			SET state = $2
			WHERE id = $1 AND state = $3`,
			transferID, transferExpired, transferPending,
		); err != nil {
			return Transfer{}, unavailable(err)
		}
		if err := notification.Insert(ctx, tx, actor.AccountID, actor.SpaceID,
			notification.KindOwnershipTransferExpired,
			map[string]any{"reason": "expired"}, now); err != nil {
			return Transfer{}, unavailable(err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Transfer{}, unavailable(err)
		}
		return Transfer{}, ErrTransferExpired
	}

	if ownerMembershipID != fromMembershipID {
		return Transfer{}, ErrTransferConflict
	}

	// 6. Атомарная смена указателя владельца и состояния передачи.
	tag, err := tx.Exec(ctx, `
		UPDATE spaces
		SET owner_membership_id = $2
		WHERE id = $1
		  AND state = 'active'
		  AND owner_membership_id = $3`,
		actor.SpaceID, actor.MembershipID, fromMembershipID,
	)
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Transfer{}, ErrTransferConflict
	}

	tag, err = tx.Exec(ctx, `
		UPDATE ownership_transfers
		SET state = $2, confirmed_at = $3
		WHERE id = $1 AND state = $4`,
		transferID, transferConfirmed, now, transferPending,
	)
	if err != nil {
		return Transfer{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Transfer{}, ErrTransferConflict
	}

	// 6. Сессии обоих отзываются; текущая сессия подтверждающего тоже.
	for _, accountID := range []string{fromAccountID, toAccountID} {
		if _, err := session.RevokeAllForAccount(ctx, tx, accountID, session.RevokedOwnershipTransfer); err != nil {
			return Transfer{}, err
		}
	}

	if err := notification.Insert(ctx, tx, toAccountID, actor.SpaceID,
		notification.KindOwnershipTransferConfirmed,
		map[string]any{"role": "owner"}, now); err != nil {
		return Transfer{}, unavailable(err)
	}
	if err := notification.Insert(ctx, tx, fromAccountID, actor.SpaceID,
		notification.KindOwnershipTransferConfirmed,
		map[string]any{"role": "member"}, now); err != nil {
		return Transfer{}, unavailable(err)
	}
	if err := insertAudit(ctx, tx, now, "ownership_transfer_confirmed",
		actor.SpaceID, actor.MembershipID, "success", `{"role":"owner"}`); err != nil {
		return Transfer{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Transfer{}, unavailable(err)
	}
	return Transfer{
		ID:               transferID,
		FromMembershipID: fromMembershipID,
		ToMembershipID:   toMembershipID,
		InitiatedAt:      initiatedAt,
		ExpiresAt:        expiresAt,
	}, nil
}

// Cancel отменяет передачу владельцем или отклоняет её целевым участником.
// Роли не меняются. Просроченная pending-передача переводится в expired.
// Current возвращает действующую передачу для любой из двух сторон. Ответ не
// содержит идентификаторов аккаунтов и членств. Просроченная передача не
// выдаётся как действующая; чтение ничего не создаёт и не продлевает.
func (s *Service) Current(ctx context.Context, actor Actor) (*Current, error) {
	now := s.Now()

	var participant bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM memberships m
			JOIN accounts a ON a.id = m.account_id
			JOIN spaces sp ON sp.id = m.space_id
			WHERE m.id = $1 AND m.space_id = $2 AND m.account_id = $3
			  AND m.state = 'active' AND a.state = 'active'
			  AND sp.state IN ('active', 'pending_deletion')
		)`,
		actor.MembershipID, actor.SpaceID, actor.AccountID,
	).Scan(&participant)
	if err != nil {
		return nil, unavailable(err)
	}
	if !participant {
		return nil, ErrNotParticipant
	}

	var current Current
	err = s.pool.QueryRow(ctx, `
		SELECT state, initiated_at, expires_at
		FROM ownership_transfers
		WHERE space_id = $1 AND state = 'pending' AND expires_at > $2
		ORDER BY initiated_at DESC
		LIMIT 1`,
		actor.SpaceID, now,
	).Scan(&current.Status, &current.RequestedAt, &current.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailable(err)
	}
	return &current, nil
}

func (s *Service) Cancel(ctx context.Context, actor Actor) (CancelOutcome, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CancelNone, unavailable(err)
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
		return CancelNone, ErrNotParticipant
	}
	if err != nil {
		return CancelNone, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return CancelNone, ErrSpaceNotActive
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
		return CancelNone, ErrNotParticipant
	}
	if err != nil {
		return CancelNone, unavailable(err)
	}
	if membershipState != membershipActive || membershipAccount != actor.AccountID {
		return CancelNone, ErrNotParticipant
	}

	var (
		transferID       string
		fromMembershipID string
		toMembershipID   string
		expiresAt        time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, from_membership_id::text, to_membership_id::text, expires_at
		FROM ownership_transfers
		WHERE space_id = $1 AND state = $2
		FOR UPDATE`,
		actor.SpaceID, transferPending,
	).Scan(&transferID, &fromMembershipID, &toMembershipID, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return CancelNone, unavailable(err)
		}
		return CancelNone, nil
	}
	if err != nil {
		return CancelNone, unavailable(err)
	}

	isFrom := actor.MembershipID == fromMembershipID
	isTo := actor.MembershipID == toMembershipID
	if !isFrom && !isTo {
		return CancelNone, ErrNotParticipant
	}
	if isFrom && ownerMembershipID != fromMembershipID {
		return CancelNone, ErrTransferConflict
	}

	if !now.Before(expiresAt) {
		if _, err := tx.Exec(ctx, `
			UPDATE ownership_transfers
			SET state = $2
			WHERE id = $1 AND state = $3`,
			transferID, transferExpired, transferPending,
		); err != nil {
			return CancelNone, unavailable(err)
		}
		if !isTo {
			targetAccountID, err := membershipAccountID(ctx, tx, toMembershipID)
			if err != nil {
				return CancelNone, err
			}
			if err := notification.Insert(ctx, tx, targetAccountID, actor.SpaceID,
				notification.KindOwnershipTransferExpired,
				map[string]any{"reason": "expired"}, now); err != nil {
				return CancelNone, unavailable(err)
			}
		}
		if err := insertAudit(ctx, tx, now, "ownership_transfer_expired",
			actor.SpaceID, actor.MembershipID, "success", `{"reason":"expired"}`); err != nil {
			return CancelNone, err
		}
		if err := tx.Commit(ctx); err != nil {
			return CancelNone, unavailable(err)
		}
		return CancelExpired, nil
	}

	tag, err := tx.Exec(ctx, `
		UPDATE ownership_transfers
		SET state = $2
		WHERE id = $1 AND state = $3`,
		transferID, transferCancelled, transferPending,
	)
	if err != nil {
		return CancelNone, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return CancelNone, ErrTransferNotPending
	}

	// Уведомление получает противоположная сторона.
	notifyMembershipID := fromMembershipID
	if isFrom {
		notifyMembershipID = toMembershipID
	}
	notifyAccountID, err := membershipAccountID(ctx, tx, notifyMembershipID)
	if err != nil {
		return CancelNone, err
	}
	if err := notification.Insert(ctx, tx, notifyAccountID, actor.SpaceID,
		notification.KindOwnershipTransferCancelled,
		map[string]any{"reason": "cancelled"}, now); err != nil {
		return CancelNone, unavailable(err)
	}

	by := "target"
	if isFrom {
		by = "owner"
	}
	metadata := fmt.Sprintf(`{"by":%q}`, by)
	if err := insertAudit(ctx, tx, now, "ownership_transfer_cancelled",
		actor.SpaceID, actor.MembershipID, "success", metadata); err != nil {
		return CancelNone, err
	}

	if err := tx.Commit(ctx); err != nil {
		return CancelNone, unavailable(err)
	}
	return CancelCancelled, nil
}

// CancelPendingForAccount отменяет незавершённую передачу, в которой аккаунт
// участвует как отдающая или принимающая сторона. Функция вызывается внутри
// транзакции смены пароля, использования резервного кода или owner-recover:
// отмена фиксируется вместе с изменением учётных данных и не может быть
// обойдена подтверждением уже недействительной передачи.
func CancelPendingForAccount(ctx context.Context, tx pgx.Tx, accountID, reason string) (int64, error) {
	now := time.Now().UTC().Truncate(time.Microsecond)

	rows, err := tx.Query(ctx, `
		UPDATE ownership_transfers AS t
		SET state = 'cancelled'
		WHERE t.state = 'pending'
		  AND (
			t.from_membership_id IN (SELECT id FROM memberships WHERE account_id = $1)
			OR t.to_membership_id IN (SELECT id FROM memberships WHERE account_id = $1)
		  )
		RETURNING t.space_id::text, t.from_membership_id::text, t.to_membership_id::text,
		          (SELECT account_id::text FROM memberships WHERE id = t.from_membership_id),
		          (SELECT account_id::text FROM memberships WHERE id = t.to_membership_id)`,
		accountID,
	)
	if err != nil {
		return 0, unavailable(err)
	}
	defer rows.Close()

	type cancelled struct {
		spaceID          string
		fromMembershipID string
		toMembershipID   string
		fromAccountID    string
		toAccountID      string
	}
	cancelledRows := make([]cancelled, 0, 1)
	for rows.Next() {
		var row cancelled
		if err := rows.Scan(&row.spaceID, &row.fromMembershipID, &row.toMembershipID,
			&row.fromAccountID, &row.toAccountID); err != nil {
			return 0, unavailable(err)
		}
		cancelledRows = append(cancelledRows, row)
	}
	if err := rows.Err(); err != nil {
		return 0, unavailable(err)
	}

	for _, row := range cancelledRows {
		actorMembershipID := row.fromMembershipID
		otherAccountID := row.toAccountID
		if row.fromAccountID != accountID {
			actorMembershipID = row.toMembershipID
			otherAccountID = row.fromAccountID
		}
		if otherAccountID != "" {
			if err := notification.Insert(ctx, tx, otherAccountID, row.spaceID,
				notification.KindOwnershipTransferCancelled,
				map[string]any{"reason": reason}, now); err != nil {
				return 0, err
			}
		}
		metadata := fmt.Sprintf(`{"reason":%q}`, reason)
		if err := insertAudit(ctx, tx, now, "ownership_transfer_cancelled",
			row.spaceID, actorMembershipID, "success", metadata); err != nil {
			return 0, err
		}
	}
	return int64(len(cancelledRows)), nil
}

// expirePendingLocked переводит просроченную pending-передачу в expired и
// уведомляет её целевого участника. Вызывается под блокировкой пространства.
func expirePendingLocked(ctx context.Context, tx pgx.Tx, spaceID string, now time.Time) error {
	rows, err := tx.Query(ctx, `
		UPDATE ownership_transfers
		SET state = $2
		WHERE space_id = $1 AND state = $3 AND expires_at <= $4
		RETURNING to_membership_id::text`,
		spaceID, transferExpired, transferPending, now,
	)
	if err != nil {
		return unavailable(err)
	}
	defer rows.Close()

	targets := make([]string, 0, 1)
	for rows.Next() {
		var membershipID string
		if err := rows.Scan(&membershipID); err != nil {
			return unavailable(err)
		}
		targets = append(targets, membershipID)
	}
	if err := rows.Err(); err != nil {
		return unavailable(err)
	}
	for _, membershipID := range targets {
		accountID, err := membershipAccountID(ctx, tx, membershipID)
		if err != nil {
			return err
		}
		if err := notification.Insert(ctx, tx, accountID, spaceID,
			notification.KindOwnershipTransferExpired,
			map[string]any{"reason": "expired"}, now); err != nil {
			return unavailable(err)
		}
	}
	return nil
}

func (s *Service) verifyPassword(ctx context.Context, accountID, secret string) ([]byte, error) {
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

func membershipAccountID(ctx context.Context, tx pgx.Tx, membershipID string) (string, error) {
	var accountID string
	err := tx.QueryRow(ctx,
		`SELECT account_id::text FROM memberships WHERE id = $1`, membershipID,
	).Scan(&accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTransferConflict
	}
	if err != nil {
		return "", unavailable(err)
	}
	return accountID, nil
}

func insertAudit(ctx context.Context, tx pgx.Tx, at time.Time, event, spaceID,
	actorMembershipID, outcome, metadata string,
) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events
			(at, event, space_id, actor_membership_id, outcome, metadata)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)`,
		at, event, spaceID, actorMembershipID, outcome, metadata,
	)
	if err != nil {
		return unavailable(err)
	}
	return nil
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
