package membership

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/notification"
	"github.com/andr-235/familyspace/core/internal/session"
)

// Service завершает членства против PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool) *Service {
	return NewWithClock(pool, time.Now)
}

// NewWithClock создаёт сервис с заданными часами: срок 720 часов проверяется
// контролируемо, без реального ожидания.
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

// Leave завершает собственное членство обычного участника. Владелец получает
// ErrOwnerCannotLeave: роль определяется по spaces.owner_membership_id, а не по
// номеру слота. Все изменения выполняются одной транзакцией.
func (s *Service) Leave(ctx context.Context, actor Actor) (Result, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Пространство блокируется первым — единый порядок с передачей,
	// приглашениями и запуском удаления. NO KEY UPDATE совместима с KEY SHARE
	// внешнего ключа уведомлений, поэтому завершение членства не вступает в
	// взаимоблокировку со сменой пароля (account → transfer).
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
		return Result{}, ErrNotActiveMember
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return Result{}, ErrSpaceNotActive
	}

	// 2. Членство блокируется и повторно проверяется по PostgreSQL.
	var (
		membershipAccount string
		membershipState   string
	)
	err = tx.QueryRow(ctx, `
		SELECT account_id::text, state
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR UPDATE`,
		actor.MembershipID, actor.SpaceID,
	).Scan(&membershipAccount, &membershipState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrNotActiveMember
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if membershipState != membershipActive || membershipAccount != actor.AccountID {
		return Result{}, ErrNotActiveMember
	}
	if ownerMembershipID == actor.MembershipID {
		return Result{}, ErrOwnerCannotLeave
	}

	if err := requireNoPendingTransfer(ctx, tx, actor.SpaceID, now); err != nil {
		return Result{}, err
	}

	return s.endLocked(ctx, tx, endRequest{
		spaceID:      actor.SpaceID,
		membershipID: actor.MembershipID,
		accountID:    actor.AccountID,
		actorID:      actor.MembershipID,
		outcome:      "left",
		reason:       "left",
		notify:       false,
		now:          now,
	})
}

// Remove исключает другого активного участника. Повторный запрос для уже
// завершённого членства идемпотентен и не меняет ended_at/purge_due_at.
func (s *Service) Remove(ctx context.Context, actor Actor, targetMembershipID string) (Result, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, unavailable(err)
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
		return Result{}, ErrNotOwner
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return Result{}, ErrSpaceNotActive
	}

	// Роль проверяется по указателю владельца и активному членству.
	var (
		actorAccount string
		actorState   string
	)
	err = tx.QueryRow(ctx, `
		SELECT account_id::text, state
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR SHARE`,
		actor.MembershipID, actor.SpaceID,
	).Scan(&actorAccount, &actorState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrNotOwner
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if actorState != membershipActive || actorAccount != actor.AccountID ||
		ownerMembershipID != actor.MembershipID {
		return Result{}, ErrNotOwner
	}

	var (
		targetAccount string
		targetState   string
		endedAt       *time.Time
		purgeDueAt    *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT account_id::text, state, ended_at, purge_due_at
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR UPDATE`,
		targetMembershipID, actor.SpaceID,
	).Scan(&targetAccount, &targetState, &endedAt, &purgeDueAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrMemberNotFound
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if targetMembershipID == ownerMembershipID || targetMembershipID == actor.MembershipID {
		return Result{}, ErrCannotRemoveOwner
	}

	if targetState != membershipActive {
		// Завершённое членство сохраняется без изменений. Повторный запрос не
		// создаёт новое окно и не перезаписывает срок.
		if endedAt == nil || purgeDueAt == nil {
			return Result{}, ErrMemberNotActive
		}
		if err := tx.Commit(ctx); err != nil {
			return Result{}, unavailable(err)
		}
		return Result{
			MembershipID: targetMembershipID,
			AccountID:    targetAccount,
			EndedAt:      *endedAt,
			PurgeDueAt:   *purgeDueAt,
			AlreadyEnded: true,
		}, nil
	}

	if err := requireNoPendingTransfer(ctx, tx, actor.SpaceID, now); err != nil {
		return Result{}, err
	}

	return s.endLocked(ctx, tx, endRequest{
		spaceID:      actor.SpaceID,
		membershipID: targetMembershipID,
		accountID:    targetAccount,
		actorID:      actor.MembershipID,
		outcome:      "excluded",
		reason:       "excluded",
		notify:       true,
		now:          now,
	})
}

// List возвращает действующий состав пространства: идентификатор членства,
// отображаемое имя и роль. Логин и account_id в ответ не входят. Чтение
// доступно обоим действующим членствам, включая пространство в
// pending_deletion; завершённые членства не показываются.
func (s *Service) List(ctx context.Context, actor Actor) ([]Member, error) {
	var spaceState string
	err := s.pool.QueryRow(ctx, `
		SELECT state FROM spaces WHERE id = $1`,
		actor.SpaceID,
	).Scan(&spaceState)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotActiveMember
	}
	if err != nil {
		return nil, unavailable(err)
	}
	if spaceState != spaceStateActive && spaceState != spaceStatePendingDeletion {
		return nil, ErrSpaceNotActive
	}

	var active bool
	err = s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM memberships m
			JOIN accounts a ON a.id = m.account_id
			WHERE m.id = $1 AND m.space_id = $2 AND m.account_id = $3
			  AND m.state = 'active' AND a.state = 'active'
		)`,
		actor.MembershipID, actor.SpaceID, actor.AccountID,
	).Scan(&active)
	if err != nil {
		return nil, unavailable(err)
	}
	if !active {
		return nil, ErrNotActiveMember
	}

	rows, err := s.pool.Query(ctx, `
		SELECT m.id::text, a.display_name,
		       CASE WHEN sp.owner_membership_id = m.id THEN 'owner' ELSE 'member' END
		FROM memberships m
		JOIN accounts a ON a.id = m.account_id
		JOIN spaces sp ON sp.id = m.space_id
		WHERE m.space_id = $1 AND m.state = 'active'
		ORDER BY m.slot`,
		actor.SpaceID,
	)
	if err != nil {
		return nil, unavailable(err)
	}
	defer rows.Close()

	members := make([]Member, 0, 2)
	for rows.Next() {
		var member Member
		if err := rows.Scan(&member.MembershipID, &member.DisplayName, &member.Role); err != nil {
			return nil, unavailable(err)
		}
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable(err)
	}
	return members, nil
}

type endRequest struct {
	spaceID      string
	membershipID string
	accountID    string
	actorID      string
	outcome      string
	reason       string
	notify       bool
	now          time.Time
}

// endLocked выполняет общую часть выхода и исключения. Вызывается под
// блокировкой пространства; все временные отметки берутся из одного now.
func (s *Service) endLocked(ctx context.Context, tx pgx.Tx, request endRequest) (Result, error) {
	var accountState string
	err := tx.QueryRow(ctx, `
		SELECT state
		FROM accounts
		WHERE id = $1
		FOR UPDATE`,
		request.accountID,
	).Scan(&accountState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrMemberNotActive
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if accountState != accountActive {
		return Result{}, ErrMemberNotActive
	}

	endedAt, purgeDueAt := EndTimes(request.now)

	tag, err := tx.Exec(ctx, `
		UPDATE memberships
		SET state = 'ended', ended_at = $2, purge_due_at = $3
		WHERE id = $1 AND state = 'active'`,
		request.membershipID, endedAt, purgeDueAt,
	)
	if err != nil {
		return Result{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Result{}, ErrMemberNotActive
	}

	tag, err = tx.Exec(ctx, `
		UPDATE accounts
		SET state = 'pending_deletion', purge_due_at = $2
		WHERE id = $1 AND state = 'active'`,
		request.accountID, purgeDueAt,
	)
	if err != nil {
		return Result{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Result{}, ErrMemberNotActive
	}

	if _, err := session.RevokeAllForAccount(ctx, tx, request.accountID,
		session.RevokedMembershipEnded); err != nil {
		return Result{}, err
	}

	if request.notify {
		if err := notification.Insert(ctx, tx, request.accountID, request.spaceID,
			notification.KindMembershipExcluded,
			map[string]any{
				"reason":       request.reason,
				"access":       "export_only",
				"purge_due_at": purgeDueAt.Format(time.RFC3339Nano),
			}, endedAt); err != nil {
			return Result{}, unavailable(err)
		}
	}

	metadata := fmt.Sprintf(`{"reason":%q}`, request.reason)
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_events
			(at, event, space_id, actor_membership_id, outcome, metadata)
		VALUES ($1, 'membership_ended', $2, $3, $4, $5::jsonb)`,
		endedAt, request.spaceID, request.actorID, request.outcome, metadata,
	)
	if err != nil {
		return Result{}, unavailable(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, unavailable(err)
	}
	return Result{
		MembershipID: request.membershipID,
		AccountID:    request.accountID,
		EndedAt:      endedAt,
		PurgeDueAt:   purgeDueAt,
	}, nil
}

// requireNoPendingTransfer запрещает изменение состава, пока передача
// действительно активна. Просроченная строка не блокирует операцию: запрет
// временный, даже если передачу ещё не перевели в expired отдельным вызовом.
func requireNoPendingTransfer(ctx context.Context, tx pgx.Tx, spaceID string, now time.Time) error {
	var pending bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM ownership_transfers
			WHERE space_id = $1 AND state = 'pending' AND expires_at > $2
		)`,
		spaceID, now,
	).Scan(&pending); err != nil {
		return unavailable(err)
	}
	if pending {
		return ErrCompositionLocked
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
