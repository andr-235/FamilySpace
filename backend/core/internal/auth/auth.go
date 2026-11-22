// Package auth проверяет логин и пароль и меняет пароль аккаунта.
//
// Неуспешный вход всегда возвращает одну и ту же ошибку независимо от того,
// существует ли логин. Для отсутствующего логина выполняется проверка
// служебного Argon2id-хеша, поэтому время ответа не выдаёт существование
// аккаунта. Пароль и его хеш не попадают в ошибки и журналы.
package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/account"
	"github.com/andr-235/familyspace/core/internal/ownership"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/session"
)

var (
	// ErrInvalidCredentials — обобщённый отказ входа. Значение не различает
	// несуществующий логин, неверный пароль и неверный текущий пароль.
	ErrInvalidCredentials = errors.New("неверный логин или пароль")
	// ErrInvalidSession — сессия отозвана или больше не принадлежит аккаунту.
	ErrInvalidSession = errors.New("сессия недействительна")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// LoginResult содержит выданную сессию. Сырые токены получает только клиент.
type LoginResult struct {
	Tokens    session.Tokens
	AccountID string
}

// Service выполняет вход и смену пароля против PostgreSQL.
type Service struct {
	pool     *pgxpool.Pool
	sessions *session.Service
}

// New создаёт сервис на существующем пуле и сервисе сессий. Служебный хеш для
// выравнивания времени создаётся заранее, а не при первом отсутствующем
// логине.
func New(pool *pgxpool.Pool, sessions *session.Service) *Service {
	_ = timingHash()
	return &Service{pool: pool, sessions: sessions}
}

// Login проверяет учётные данные и создаёт новую серверную сессию.
//
// Для аккаунта в pending_deletion или без действующего членства выдаётся
// только export_only. Сессия не создаётся ни при одном отказе.
//
// Пароль проверяется до транзакции, затем строка аккаунта блокируется FOR SHARE
// и хеш сверяется повторно. Смена пароля и owner-recover блокируют ту же строку
// FOR UPDATE, поэтому вход, прочитавший старый хеш, не может создать сессию
// после отзыва: он либо ждёт смену пароля и видит новый хеш, либо завершает
// вставку сессии раньше, и отзыв гасит её.
func (s *Service) Login(ctx context.Context, login, secret string) (LoginResult, error) {
	normalized, valid := account.NormalizeLogin(login)
	if !valid {
		verifyDummy(secret)
		return LoginResult{}, ErrInvalidCredentials
	}

	var (
		accountID  string
		storedHash []byte
	)
	err := s.pool.QueryRow(ctx, `
		SELECT id, password_hash
		FROM accounts
		WHERE login = $1`,
		normalized,
	).Scan(&accountID, &storedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		verifyDummy(secret)
		return LoginResult{}, ErrInvalidCredentials
	}
	if err != nil {
		return LoginResult{}, unavailable(err)
	}

	ok, err := password.Verify(secret, storedHash)
	if err != nil || !ok {
		return LoginResult{}, ErrInvalidCredentials
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LoginResult{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		currentHash  []byte
		accountState string
		membershipID string
		spaceState   string
	)
	err = tx.QueryRow(ctx, `
		SELECT a.password_hash, a.state,
		       coalesce(m.id::text, ''), coalesce(sp.state, '')
		FROM accounts a
		LEFT JOIN memberships m ON m.account_id = a.id AND m.state = 'active'
		LEFT JOIN spaces sp ON sp.id = m.space_id AND sp.state <> 'purged'
		WHERE a.id = $1
		FOR SHARE OF a`,
		accountID,
	).Scan(&currentHash, &accountState, &membershipID, &spaceState)
	if errors.Is(err, pgx.ErrNoRows) {
		return LoginResult{}, ErrInvalidCredentials
	}
	if err != nil {
		return LoginResult{}, unavailable(err)
	}
	// Пока пароль проверялся, его могли изменить. Отзыв сессий уже прошёл или
	// пройдёт после нашей блокировки; в обоих случаях старый пароль больше не
	// даёт доступа.
	if !bytes.Equal(currentHash, storedHash) {
		return LoginResult{}, ErrInvalidCredentials
	}

	scope := session.ScopeFull
	if accountState != "active" || membershipID == "" {
		scope = session.ScopeExportOnly
	}
	if scope == session.ScopeFull {
		switch spaceState {
		case "active", "pending_deletion":
		default:
			scope = session.ScopeExportOnly
		}
	}

	tokens, err := s.sessions.IssueTx(ctx, tx, accountID, scope)
	if err != nil {
		return LoginResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return LoginResult{}, unavailable(err)
	}
	return LoginResult{Tokens: tokens, AccountID: accountID}, nil
}

// ChangePassword заменяет пароль после подтверждения текущего.
//
// Обновление пароля и отзыв всех сессий выполняются одной транзакцией. Строка
// аккаунта блокируется, поэтому два конкурентных запроса не могут оба
// подтвердить старый пароль: второй видит уже новый хеш и отзывается вместе с
// остальными сессиями.
func (s *Service) ChangePassword(ctx context.Context, sessionID, accountID, current, next string) error {
	if err := password.Validate(next); err != nil {
		return err
	}
	nextHash, err := password.Hash(next)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var storedHash []byte
	err = tx.QueryRow(ctx,
		`SELECT password_hash FROM accounts WHERE id = $1 FOR UPDATE`,
		accountID,
	).Scan(&storedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidSession
	}
	if err != nil {
		return unavailable(err)
	}

	var sessionActive bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sessions
			WHERE id = $1 AND account_id = $2 AND revoked_at IS NULL
		)`,
		sessionID, accountID,
	).Scan(&sessionActive); err != nil {
		return unavailable(err)
	}
	if !sessionActive {
		return ErrInvalidSession
	}

	ok, err := password.Verify(current, storedHash)
	if err != nil || !ok {
		return ErrInvalidCredentials
	}

	if _, err := tx.Exec(ctx, `
		UPDATE accounts
		SET password_hash = $2, password_changed_at = now()
		WHERE id = $1`,
		accountID, nextHash,
	); err != nil {
		return unavailable(err)
	}
	// Незавершённая передача владения отменяется в той же транзакции: после
	// смены пароля её уже нельзя подтвердить старым учётным данным.
	if _, err := ownership.CancelPendingForAccount(ctx, tx, accountID,
		session.RevokedPasswordChange); err != nil {
		return err
	}
	if _, err := session.RevokeAllForAccount(ctx, tx, accountID, session.RevokedPasswordChange); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return unavailable(err)
	}
	return nil
}

var (
	dummyHashOnce sync.Once
	dummyHash     []byte
)

// timingHash создаёт служебный хеш с параметрами ADR 0008. Значение не
// является паролем пользователя и не сохраняется в базе.
func timingHash() []byte {
	dummyHashOnce.Do(func() {
		hash, err := password.Hash("familyspace-timing-equalization-dummy")
		if err == nil {
			dummyHash = hash
		}
	})
	return dummyHash
}

func verifyDummy(secret string) {
	hash := timingHash()
	if len(hash) == 0 {
		return
	}
	_, _ = password.Verify(secret, hash)
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
