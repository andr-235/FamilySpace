package recovery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/session"
)

// GrantTTL — срок жизни recovery grant: 15 минут.
const GrantTTL = 15 * time.Minute

// Grant — выданный клиенту токен процедуры восстановления. В базе хранится
// только его SHA-256.
type Grant struct {
	Token     string
	ExpiresAt time.Time
}

// PasswordResult — аккаунт, для которого завершено восстановление, и
// пересчитанный на сервере scope будущей сессии.
type PasswordResult struct {
	AccountID string
	Scope     string
}

// Service выполняет восстановление против PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
}

// New создаёт сервис на существующем пуле соединений.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// Verify проверяет резервный код. В одной транзакции код помечается
// использованным, все сессии аккаунта отзываются, затрагивающая аккаунт
// незавершённая передача владения отменяется и создаётся grant на 15 минут.
// Незавершённая смена пароля не возвращает код в оборот.
func (s *Service) Verify(ctx context.Context, input string) (Grant, error) {
	codeHash, ok := HashInput(input)
	if !ok {
		return Grant{}, ErrInvalidCode
	}

	// Токен создаётся до транзакции: отказ источника случайности не должен
	// оставлять погашенный код или отозванные сессии.
	token, err := newGrantToken()
	if err != nil {
		return Grant{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Grant{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var accountID string
	err = tx.QueryRow(ctx,
		`SELECT account_id FROM recovery_codes WHERE code_hash = $1`, codeHash,
	).Scan(&accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrInvalidCode
	}
	if err != nil {
		return Grant{}, unavailable(err)
	}

	// Единый порядок блокировок account → code совпадает с перевыпуском и
	// owner-recover и исключает взаимную блокировку.
	var accountState string
	if err := tx.QueryRow(ctx,
		`SELECT state FROM accounts WHERE id = $1 FOR UPDATE`, accountID,
	).Scan(&accountState); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Grant{}, ErrInvalidCode
		}
		return Grant{}, unavailable(err)
	}

	var (
		codeID string
		usedAt *time.Time
	)
	err = tx.QueryRow(ctx,
		`SELECT id, used_at FROM recovery_codes WHERE code_hash = $1 FOR UPDATE`, codeHash,
	).Scan(&codeID, &usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrInvalidCode
	}
	if err != nil {
		return Grant{}, unavailable(err)
	}
	if usedAt != nil {
		return Grant{}, ErrInvalidCode
	}

	tag, err := tx.Exec(ctx,
		`UPDATE recovery_codes SET used_at = now() WHERE id = $1 AND used_at IS NULL`, codeID)
	if err != nil {
		return Grant{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Grant{}, ErrInvalidCode
	}

	if _, err := session.RevokeAllForAccount(ctx, tx, accountID, session.RevokedRecoveryCode); err != nil {
		return Grant{}, err
	}

	// Прежние действующие grant гасятся: одновременно действует только один.
	if _, err := tx.Exec(ctx,
		`UPDATE recovery_grants SET state = 'expired' WHERE account_id = $1 AND state = 'active'`,
		accountID,
	); err != nil {
		return Grant{}, unavailable(err)
	}

	if _, err := cancelPendingTransfers(ctx, tx, accountID); err != nil {
		return Grant{}, err
	}

	var expiresAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO recovery_grants (account_id, token_hash, expires_at, state)
		VALUES ($1, $2, now() + make_interval(secs => $3), 'active')
		RETURNING expires_at`,
		accountID, hashToken(token), GrantTTL.Seconds(),
	).Scan(&expiresAt)
	if err != nil {
		return Grant{}, unavailable(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Grant{}, unavailable(err)
	}
	return Grant{Token: token, ExpiresAt: expiresAt}, nil
}

// SetPassword завершает восстановление: проверяет grant, записывает новый
// Argon2id-хеш, обновляет password_changed_at, гасит grant и пересчитывает
// scope. Все операции выполняются одной транзакцией.
func (s *Service) SetPassword(ctx context.Context, grantToken, next string) (PasswordResult, error) {
	if grantToken == "" {
		return PasswordResult{}, ErrInvalidGrant
	}
	if err := password.Validate(next); err != nil {
		return PasswordResult{}, err
	}
	nextHash, err := password.Hash(next)
	if err != nil {
		return PasswordResult{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PasswordResult{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var accountID string
	err = tx.QueryRow(ctx,
		`SELECT account_id FROM recovery_grants WHERE token_hash = $1`, hashToken(grantToken),
	).Scan(&accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PasswordResult{}, ErrInvalidGrant
	}
	if err != nil {
		return PasswordResult{}, unavailable(err)
	}

	// Порядок блокировок account → grant совпадает с owner-recover.
	var lockedAccountState string
	if err := tx.QueryRow(ctx,
		`SELECT state FROM accounts WHERE id = $1 FOR UPDATE`, accountID,
	).Scan(&lockedAccountState); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PasswordResult{}, ErrInvalidGrant
		}
		return PasswordResult{}, unavailable(err)
	}

	var (
		grantID   string
		state     string
		expiresAt time.Time
		usedAt    *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT id, state, expires_at, used_at
		FROM recovery_grants
		WHERE token_hash = $1
		FOR UPDATE`, hashToken(grantToken),
	).Scan(&grantID, &state, &expiresAt, &usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PasswordResult{}, ErrInvalidGrant
	}
	if err != nil {
		return PasswordResult{}, unavailable(err)
	}
	if state != "active" || usedAt != nil || !time.Now().Before(expiresAt) {
		return PasswordResult{}, ErrInvalidGrant
	}

	if _, err := tx.Exec(ctx, `
		UPDATE accounts
		SET password_hash = $2, password_changed_at = now()
		WHERE id = $1`,
		accountID, nextHash,
	); err != nil {
		return PasswordResult{}, unavailable(err)
	}

	// Сессии, созданные старым паролем до завершения процедуры, тоже
	// отзываются. Новая сессия выдаётся уже после COMMIT.
	if _, err := session.RevokeAllForAccount(ctx, tx, accountID, session.RevokedRecoveryPassword); err != nil {
		return PasswordResult{}, err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE recovery_grants
		SET state = 'used', used_at = now()
		WHERE id = $1 AND state = 'active' AND used_at IS NULL`,
		grantID,
	)
	if err != nil {
		return PasswordResult{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return PasswordResult{}, ErrInvalidGrant
	}

	if _, err := cancelPendingTransfers(ctx, tx, accountID); err != nil {
		return PasswordResult{}, err
	}

	var (
		accountState string
		membershipID string
		spaceState   string
	)
	if err := tx.QueryRow(ctx, `
		SELECT a.state, coalesce(m.id::text, ''), coalesce(sp.state, '')
		FROM accounts a
		LEFT JOIN memberships m ON m.account_id = a.id AND m.state = 'active'
		LEFT JOIN spaces sp ON sp.id = m.space_id AND sp.state <> 'purged'
		WHERE a.id = $1`, accountID,
	).Scan(&accountState, &membershipID, &spaceState); err != nil {
		return PasswordResult{}, unavailable(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return PasswordResult{}, unavailable(err)
	}
	return PasswordResult{AccountID: accountID, Scope: scopeFor(accountState, membershipID, spaceState)}, nil
}

// Reissue аннулирует все прежние коды и создаёт новый набор из десяти кодов.
// Требуется подтверждение текущего пароля; операция атомарна.
func (s *Service) Reissue(ctx context.Context, accountID, current string) ([]Code, error) {
	codes, err := GenerateSet()
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var storedHash []byte
	err = tx.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1 FOR UPDATE`, accountID,
	).Scan(&storedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, unavailable(err)
	}

	ok, err := password.Verify(current, storedHash)
	if err != nil || !ok {
		return nil, ErrInvalidCredentials
	}

	if err := ReplaceCodes(ctx, tx, accountID, codes); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, unavailable(err)
	}
	return codes, nil
}

// cancelPendingTransfers отменяет незавершённую передачу владения, если
// аккаунт участвует в ней как отдающая или принимающая сторона.
func cancelPendingTransfers(ctx context.Context, tx Execer, accountID string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE ownership_transfers
		SET state = 'cancelled'
		WHERE state = 'pending'
		  AND (
			from_membership_id IN (SELECT id FROM memberships WHERE account_id = $1)
			OR to_membership_id IN (SELECT id FROM memberships WHERE account_id = $1)
		  )`,
		accountID,
	)
	if err != nil {
		return 0, unavailable(err)
	}
	return tag.RowsAffected(), nil
}

func scopeFor(accountState, membershipID, spaceState string) string {
	if accountState != "active" || membershipID == "" {
		return session.ScopeExportOnly
	}
	switch spaceState {
	case "active", "pending_deletion":
		return session.ScopeFull
	default:
		return session.ScopeExportOnly
	}
}

func newGrantToken() (string, error) {
	return newGrantTokenFrom(rand.Reader)
}

func newGrantTokenFrom(reader io.Reader) (string, error) {
	buffer := make([]byte, TokenBytes)
	if _, err := io.ReadFull(reader, buffer); err != nil {
		return "", fmt.Errorf("%w: %v", ErrRandomSource, err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
