package setup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// SessionTTL и sessionScope соответствуют ADR 0007. Полная модель сессий,
	// включая вход, продление и отзыв, реализуется задачами 3.x; здесь
	// выдаётся только сессия, необходимая принятому setup-flow.
	SessionTTL   = 30 * 24 * time.Hour
	sessionScope = "full"

	sessionTokenLength = 32
)

var (
	// ErrConfigured означает, что действующее пространство уже существует.
	ErrConfigured = errors.New("настройка уже выполнена")
	// ErrConflict означает, что данные владельца не могут быть сохранены:
	// например, логин уже занят оставшимся аккаунтом.
	ErrConflict = errors.New("данные владельца не могут быть сохранены")
	// ErrUnavailable — единственное описание отказа PostgreSQL без значений
	// DSN, роли и данных запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// uniqueViolationConstraint достаёт имя нарушенного уникального ограничения.
func uniqueViolationConstraint(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName, true
	}
	return "", false
}

// Owner — проверенные данные владельца и готовый хеш пароля.
type Owner struct {
	Login        string
	DisplayName  string
	PasswordHash []byte
}

// Result — идентификаторы созданных строк.
type Result struct {
	AccountID    string
	SpaceID      string
	MembershipID string
}

// Session — сырые значения, которые получает только клиент.
type Session struct {
	Token     string
	CSRFToken string
}

// Service выполняет настройку и выдачу сессии против PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
}

// New создаёт сервис на существующем пуле соединений.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// Configured сообщает, существует ли пространство в любом состоянии, кроме
// purged. Состояния pending_deletion и purging мастер не открывают.
func (s *Service) Configured(ctx context.Context) (bool, error) {
	var configured bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM spaces WHERE state <> 'purged')`).Scan(&configured)
	if err != nil {
		return false, unavailable(err)
	}
	return configured, nil
}

// CreateOwner создаёт аккаунт владельца, пространство и членство слота 1
// одной транзакцией. Уникальный индекс действующего пространства отсекает
// конкурентное создание; при отказе не остаётся ни одной строки.
func (s *Service) CreateOwner(ctx context.Context, owner Owner) (Result, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var configured bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM spaces WHERE state <> 'purged')`).Scan(&configured); err != nil {
		return Result{}, unavailable(err)
	}
	if configured {
		return Result{}, ErrConfigured
	}

	var result Result
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
		VALUES ($1, $2, $3, now(), 'active')
		RETURNING id`,
		owner.Login, owner.DisplayName, owner.PasswordHash,
	).Scan(&result.AccountID)
	if err != nil {
		return Result{}, classify(err)
	}

	if err := tx.QueryRow(ctx,
		`INSERT INTO spaces (state) VALUES ('active') RETURNING id`).Scan(&result.SpaceID); err != nil {
		return Result{}, classify(err)
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		VALUES ($1, $2, 1, 'active', $3)
		RETURNING id`,
		result.SpaceID, result.AccountID, ownerAuthorAlias,
	).Scan(&result.MembershipID); err != nil {
		return Result{}, classify(err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`,
		result.SpaceID, result.MembershipID,
	); err != nil {
		return Result{}, classify(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, classify(err)
	}
	return result, nil
}

// CreateSession выдаёт серверную сессию владельца после успешной настройки.
// Ошибка не отменяет настройку: владелец сможет войти обычным способом после
// реализации задач 3.x.
func (s *Service) CreateSession(ctx context.Context, accountID string) (Session, error) {
	token, err := randomToken()
	if err != nil {
		return Session{}, err
	}
	csrfToken, err := randomToken()
	if err != nil {
		return Session{}, err
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO sessions (account_id, token_hash, csrf_token_hash, scope, absolute_expires_at)
		VALUES ($1, $2, $3, $4, now() + ($5 * interval '1 second'))`,
		accountID, hashToken(token), hashToken(csrfToken), sessionScope, int64(SessionTTL/time.Second),
	)
	if err != nil {
		return Session{}, unavailable(err)
	}
	return Session{Token: token, CSRFToken: csrfToken}, nil
}

func randomToken() (string, error) {
	buffer := make([]byte, sessionTokenLength)
	if _, err := rand.Read(buffer); err != nil {
		return "", errors.New("источник случайных чисел недоступен")
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// classify переводит ошибку PostgreSQL в безопасное описание. Текст драйвера
// может содержать значения строк, поэтому наружу он не выводится.
func classify(err error) error {
	if constraint, ok := uniqueViolationConstraint(err); ok {
		if constraint == "spaces_one_active_key" {
			return ErrConfigured
		}
		return ErrConflict
	}
	return unavailable(err)
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
