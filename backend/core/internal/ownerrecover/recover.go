// Package ownerrecover реализует локальную аварийную команду owner-recover.
//
// Команда нацелена только на аккаунт текущего владельца пространства, который
// определяется исключительно указателем spaces.owner_membership_id. Она не
// создаёт аккаунтов, не меняет роли и не переносит владение, не доступна через
// HTTP и не принимает пароль из аргументов или переменных окружения.
package ownerrecover

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/session"
)

var (
	// ErrNoOwner — действующее пространство отсутствует, поэтому сбрасывать
	// нечего.
	ErrNoOwner = errors.New("текущий владелец не найден")
	// ErrInvalidState — указатель владельца, членство или аккаунт
	// противоречат схеме. Команда ничего не меняет.
	ErrInvalidState = errors.New("состояние владельца противоречиво")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// auditMetadata — закрытый набор полей аудита. Значения не содержат логина,
// имени, пароля, хеша, кодов, токенов, IP и user agent.
const auditMetadata = `{"source":"local_cli","target":"current_owner"}`

// Result — строки, которые были изменены успешной транзакцией.
type Result struct {
	SpaceID      string
	MembershipID string
	AccountID    string
}

// Service выполняет owner-recover против PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
}

// New создаёт сервис на существующем пуле соединений.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// Recover заменяет пароль текущего владельца, отзывает его сессии и коды,
// отменяет незавершённую передачу владения и пишет безопасное событие аудита.
// Все изменения выполняются одной транзакцией.
func (s *Service) Recover(ctx context.Context, next string) (Result, error) {
	if err := password.Validate(next); err != nil {
		return Result{}, err
	}
	nextHash, err := password.Hash(next)
	if err != nil {
		return Result{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// NO KEY UPDATE: совместима с KEY SHARE уведомлений и конфликтует с
	// изменением состояния пространства, включая запуск удаления.
	var (
		spaceID        string
		spaceState     string
		ownerMembersID *string
	)
	err = tx.QueryRow(ctx, `
		SELECT id, state, owner_membership_id
		FROM spaces
		WHERE state <> 'purged'
		FOR NO KEY UPDATE`).Scan(&spaceID, &spaceState, &ownerMembersID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrNoOwner
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if ownerMembersID == nil || *ownerMembersID == "" {
		return Result{}, ErrInvalidState
	}

	var (
		membershipID    string
		membershipSpace string
		accountID       string
		membershipState string
	)
	err = tx.QueryRow(ctx, `
		SELECT id, space_id, account_id, state
		FROM memberships
		WHERE id = $1
		FOR UPDATE`, *ownerMembersID).Scan(
		&membershipID, &membershipSpace, &accountID, &membershipState,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrInvalidState
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	if membershipSpace != spaceID || membershipState != "active" {
		return Result{}, ErrInvalidState
	}

	var accountState string
	err = tx.QueryRow(ctx,
		`SELECT state FROM accounts WHERE id = $1 FOR UPDATE`, accountID,
	).Scan(&accountState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrInvalidState
	}
	if err != nil {
		return Result{}, unavailable(err)
	}
	// Команда сбрасывает пароль только аккаунта, который ещё не очищен.
	// Состояния активного и ожидающего удаления разрешены: владелец может
	// восстановить доступ, чтобы отменить удаление до очистки.
	if accountState != "active" && accountState != "pending_deletion" {
		return Result{}, ErrInvalidState
	}

	if _, err := tx.Exec(ctx, `
		UPDATE accounts
		SET password_hash = $2, password_changed_at = now()
		WHERE id = $1`, accountID, nextHash,
	); err != nil {
		return Result{}, unavailable(err)
	}

	if _, err := session.RevokeAllForAccount(ctx, tx, accountID, session.RevokedOwnerRecover); err != nil {
		return Result{}, err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM recovery_codes WHERE account_id = $1`, accountID,
	); err != nil {
		return Result{}, unavailable(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE recovery_grants
		SET state = 'expired'
		WHERE account_id = $1 AND state = 'active'`, accountID,
	); err != nil {
		return Result{}, unavailable(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ownership_transfers
		SET state = 'cancelled'
		WHERE space_id = $1 AND state = 'pending'`, spaceID,
	); err != nil {
		return Result{}, unavailable(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_events (event, space_id, actor_membership_id, outcome, metadata)
		VALUES ('owner_recover', $1, $2, 'success', $3::jsonb)`,
		spaceID, membershipID, auditMetadata,
	); err != nil {
		return Result{}, unavailable(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, unavailable(err)
	}
	return Result{SpaceID: spaceID, MembershipID: membershipID, AccountID: accountID}, nil
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
