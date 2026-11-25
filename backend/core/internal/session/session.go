// Package session выдаёт, проверяет и отзывает серверные сессии по ADR 0007.
//
// В PostgreSQL хранится только SHA-256 токена и CSRF-токена. Сырые значения
// существуют лишь в cookie и ответе клиенту. Срок бездействия — 7 дней,
// абсолютный срок — 30 дней; last_seen_at обновляется не чаще раза в час.
package session

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// CookieName — имя cookie серверной сессии.
	CookieName = "fs_session"
	// CSRFHeader — заголовок CSRF-токена, привязанного к сессии.
	CSRFHeader = "X-CSRF-Token"

	// IdleTimeout — срок бездействия, AbsoluteTimeout — абсолютный срок.
	IdleTimeout     = 7 * 24 * time.Hour
	AbsoluteTimeout = 30 * 24 * time.Hour
	// TouchInterval ограничивает частоту обновления last_seen_at.
	TouchInterval = time.Hour
	// CleanupRetention сохраняет истёкшие и отозванные строки для аудита,
	// прежде чем фоновая очистка удалит их.
	CleanupRetention = 30 * 24 * time.Hour

	// TokenBytes — размер случайного токена: 256 бит.
	TokenBytes = 32

	// CSRFSchemeDerived — CSRF выводится из сессионного секрета (ADR 0014).
	// CSRFSchemeLegacy — случайный CSRF, выданный до появления вывода.
	CSRFSchemeDerived = "derived"
	CSRFSchemeLegacy  = "legacy"
	// CSRFContext — доменное разделение производного CSRF.
	CSRFContext = "familyspace:session-csrf:v1"

	// ScopeFull — полный доступ, ScopeExportOnly — только экспорт и выход.
	ScopeFull       = "full"
	ScopeExportOnly = "export_only"

	// Причины отзыва. События разделов 4–8 используют тот же механизм.
	RevokedLogout            = "logout"
	RevokedPasswordChange    = "password_change"
	RevokedRecoveryCode      = "recovery_code"
	RevokedRecoveryPassword  = "recovery_password"
	RevokedMembershipEnded   = "membership_ended"
	RevokedOwnershipTransfer = "ownership_transfer"
	RevokedSpaceDeletion     = "space_deletion"
	RevokedOwnerRecover      = "owner_recover"
	RevokedLoginFailure      = "login_failure"
)

var (
	// ErrInvalid — единственный ответ на отсутствующую, отозванную или
	// истёкшую сессию. Причина наружу не различается.
	ErrInvalid = errors.New("сессия недействительна")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// Tokens — сырые значения, которые получает только клиент.
type Tokens struct {
	SessionID         string
	Token             string
	CSRFToken         string
	AbsoluteExpiresAt time.Time
}

// Principal — проверенная серверная сессия и текущие полномочия аккаунта.
type Principal struct {
	SessionID    string
	AccountID    string
	SessionScope string
	// Scope — действительный scope с учётом состояния аккаунта и членства.
	Scope         string
	CSRFTokenHash []byte
	CSRFScheme    string

	CreatedAt         time.Time
	LastSeenAt        time.Time
	AbsoluteExpiresAt time.Time

	Login            string
	DisplayName      string
	AccountState     string
	AccountCreatedAt time.Time
	PurgeDueAt       *time.Time

	MembershipID       string
	SpaceID            string
	Slot               int
	AuthorAlias        string
	MembershipJoinedAt time.Time
	SpaceState         string
	IsOwner            bool
}

// Service работает с сессиями на существующем пуле соединений.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool) *Service {
	return NewWithClock(pool, time.Now)
}

// NewWithClock создаёт сервис с заданными часами. Часы используются и для
// выдачи, и для проверки сроков, поэтому границы проверяются контролируемо.
func NewWithClock(pool *pgxpool.Pool, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, now: now}
}

// Now возвращает текущее время сервиса.
func (s *Service) Now() time.Time {
	return s.now().UTC()
}

// Issue создаёт новую сессию, не переиспользуя прежний токен.
func (s *Service) Issue(ctx context.Context, accountID, scope string) (Tokens, error) {
	return s.issue(ctx, s.pool, accountID, scope)
}

// IssueTx создаёт сессию в транзакции вызывающего кода. Вход использует его,
// чтобы удерживать блокировку строки аккаунта до вставки сессии: конкурентная
// смена пароля не сможет отозвать сессию, которой ещё не было.
func (s *Service) IssueTx(ctx context.Context, tx pgx.Tx, accountID, scope string) (Tokens, error) {
	return s.issue(ctx, tx, accountID, scope)
}

// rowQuerier — общая часть pgxpool.Pool и pgx.Tx, нужная для вставки сессии.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Service) issue(ctx context.Context, db rowQuerier, accountID, scope string) (Tokens, error) {
	if scope != ScopeFull && scope != ScopeExportOnly {
		return Tokens{}, errors.New("недопустимый scope сессии")
	}

	token, err := randomToken()
	if err != nil {
		return Tokens{}, err
	}
	csrfToken, err := DeriveCSRF(token)
	if err != nil {
		return Tokens{}, err
	}

	now := s.Now()
	absolute := now.Add(AbsoluteTimeout)

	var id string
	err = db.QueryRow(ctx, `
		INSERT INTO sessions (account_id, token_hash, csrf_token_hash, csrf_scheme, scope,
		                      created_at, last_seen_at, absolute_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $6, $7)
		RETURNING id`,
		accountID, hashToken(token), hashToken(csrfToken), CSRFSchemeDerived, scope, now, absolute,
	).Scan(&id)
	if err != nil {
		return Tokens{}, unavailable(err)
	}

	return Tokens{
		SessionID:         id,
		Token:             token,
		CSRFToken:         csrfToken,
		AbsoluteExpiresAt: absolute,
	}, nil
}

// Authenticate проверяет токен и возвращает действительные полномочия.
// Отозванная, истёкшая по бездействию или абсолютному сроку сессия даёт
// ErrInvalid. Состояние аккаунта и членства читается из базы на каждом
// запросе, поэтому отзыв и исключение действуют немедленно.
func (s *Service) Authenticate(ctx context.Context, token string) (Principal, error) {
	if token == "" {
		return Principal{}, ErrInvalid
	}

	var (
		principal        Principal
		revoked          bool
		purgeDue         time.Time
		hasPurgeDue      bool
		membershipJoined time.Time
	)
	err := s.pool.QueryRow(ctx, `
		SELECT s.id, s.account_id, s.scope, s.csrf_token_hash, s.csrf_scheme,
		       s.created_at, s.last_seen_at, s.absolute_expires_at,
		       s.revoked_at IS NOT NULL,
		       a.login, a.display_name, a.state, a.created_at,
		       coalesce(a.purge_due_at, to_timestamp(0)), a.purge_due_at IS NOT NULL,
		       coalesce(m.id::text, ''), coalesce(m.space_id::text, ''),
		       coalesce(m.slot, 0), coalesce(m.author_alias, ''),
		       coalesce(m.joined_at, to_timestamp(0)),
		       coalesce(sp.state, ''),
		       coalesce(sp.owner_membership_id = m.id, false)
		FROM sessions s
		JOIN accounts a ON a.id = s.account_id
		LEFT JOIN memberships m ON m.account_id = a.id AND m.state = 'active'
		LEFT JOIN spaces sp ON sp.id = m.space_id AND sp.state <> 'purged'
		WHERE s.token_hash = $1`,
		hashToken(token),
	).Scan(
		&principal.SessionID, &principal.AccountID, &principal.SessionScope,
		&principal.CSRFTokenHash, &principal.CSRFScheme,
		&principal.CreatedAt, &principal.LastSeenAt, &principal.AbsoluteExpiresAt,
		&revoked,
		&principal.Login, &principal.DisplayName, &principal.AccountState, &principal.AccountCreatedAt,
		&purgeDue, &hasPurgeDue,
		&principal.MembershipID, &principal.SpaceID,
		&principal.Slot, &principal.AuthorAlias, &membershipJoined,
		&principal.SpaceState, &principal.IsOwner,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrInvalid
	}
	if err != nil {
		return Principal{}, unavailable(err)
	}
	if revoked {
		return Principal{}, ErrInvalid
	}

	now := s.Now()
	if !now.Before(principal.AbsoluteExpiresAt) {
		return Principal{}, ErrInvalid
	}
	if now.Sub(principal.LastSeenAt) >= IdleTimeout {
		return Principal{}, ErrInvalid
	}

	// Обновление активности выполняется условно в PostgreSQL: после первой
	// записи последующие параллельные запросы в пределах часа условие уже не
	// выполняют.
	if now.Sub(principal.LastSeenAt) >= TouchInterval {
		tag, err := s.pool.Exec(ctx, `
			UPDATE sessions
			SET last_seen_at = $2
			WHERE id = $1
			  AND revoked_at IS NULL
			  AND last_seen_at <= $2::timestamptz - make_interval(secs => $3)`,
			principal.SessionID, now, TouchInterval.Seconds())
		if err != nil {
			return Principal{}, unavailable(err)
		}
		if tag.RowsAffected() > 0 {
			principal.LastSeenAt = now
		}
	}

	if hasPurgeDue {
		principal.PurgeDueAt = &purgeDue
	}
	principal.MembershipJoinedAt = membershipJoined
	principal.Scope = effectiveScope(principal)
	return principal, nil
}

// VerifyCSRF сравнивает токен из заголовка с хешем, привязанным к сессии.
// Токен сам по себе не даёт полномочий: проверка выполняется только после
// успешной аутентификации сессии.
func VerifyCSRF(principal Principal, token string) bool {
	if token == "" || len(principal.CSRFTokenHash) != sha256.Size {
		return false
	}
	actual := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(actual[:], principal.CSRFTokenHash) == 1
}

// DeriveCSRF выводит CSRF из сессионного секрета по ADR 0014. Cookie хранит
// base64url-представление 32 случайных байт; HMAC с доменным разделением даёт
// стабильное значение во всех вкладках и после перезапуска.
func DeriveCSRF(sessionToken string) (string, error) {
	key, err := base64.RawURLEncoding.DecodeString(sessionToken)
	if err != nil || len(key) != TokenBytes {
		return "", ErrInvalid
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(CSRFContext))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// RecoverCSRF возвращает производный CSRF для уже проверенной сессии. Сессия
// со случайным CSRF переводится в схему derived атомарно и идемпотентно; при
// конкурентном переходе обе вкладки получают одно и то же значение. Отзыв не
// снимается: отозванная сессия остаётся недействительной.
func (s *Service) RecoverCSRF(ctx context.Context, principal Principal, sessionToken string) (string, error) {
	token, err := DeriveCSRF(sessionToken)
	if err != nil {
		return "", ErrInvalid
	}
	if principal.CSRFScheme == CSRFSchemeDerived {
		return token, nil
	}
	if principal.CSRFScheme != CSRFSchemeLegacy {
		return "", ErrInvalid
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE sessions
		SET csrf_token_hash = $2, csrf_scheme = $3
		WHERE id = $1 AND csrf_scheme = $4 AND revoked_at IS NULL`,
		principal.SessionID, hashToken(token), CSRFSchemeDerived, CSRFSchemeLegacy)
	if err != nil {
		return "", unavailable(err)
	}
	if tag.RowsAffected() > 0 {
		return token, nil
	}

	// Строку уже перевели или отозвали. Повторное чтение различает эти
	// состояния без гонки: отозванная сессия не возвращается в работу.
	var (
		scheme  string
		revoked bool
	)
	err = s.pool.QueryRow(ctx, `
		SELECT csrf_scheme, revoked_at IS NOT NULL
		FROM sessions
		WHERE id = $1`,
		principal.SessionID,
	).Scan(&scheme, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalid
	}
	if err != nil {
		return "", unavailable(err)
	}
	if revoked || scheme != CSRFSchemeDerived {
		return "", ErrInvalid
	}
	return token, nil
}

// Revoke отзывает одну сессию. Повторный отзыв не является ошибкой.
func (s *Service) Revoke(ctx context.Context, sessionID, reason string) error {
	if err := validateReason(reason); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE sessions
		SET revoked_at = now(), revoked_reason = $2
		WHERE id = $1 AND revoked_at IS NULL`,
		sessionID, reason)
	if err != nil {
		return unavailable(err)
	}
	return nil
}

// Execer объединяет пул и транзакцию: единый механизм отзыва используется и
// самостоятельными событиями, и сменой пароля внутри её транзакции.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// RevokeAllForAccount отзывает все действующие сессии аккаунта. События
// разделов 4–8 (резервный код, исключение, owner-recover) используют эту
// функцию; смена пароля вызывает её внутри своей транзакции.
func RevokeAllForAccount(ctx context.Context, db Execer, accountID, reason string) (int64, error) {
	if err := validateReason(reason); err != nil {
		return 0, err
	}
	tag, err := db.Exec(ctx, `
		UPDATE sessions
		SET revoked_at = now(), revoked_reason = $2
		WHERE account_id = $1 AND revoked_at IS NULL`,
		accountID, reason)
	if err != nil {
		return 0, unavailable(err)
	}
	return tag.RowsAffected(), nil
}

// RevokeAllForSpace отзывает сессии всех аккаунтов, связанных с пространством.
// Механизм подготовлен для удаления пространства и передачи владения; сами
// события реализуются разделами 6 и 8.
func RevokeAllForSpace(ctx context.Context, db Execer, spaceID, reason string) (int64, error) {
	if err := validateReason(reason); err != nil {
		return 0, err
	}
	tag, err := db.Exec(ctx, `
		UPDATE sessions AS s
		SET revoked_at = now(), revoked_reason = $2
		FROM memberships AS m
		WHERE m.account_id = s.account_id
		  AND m.space_id = $1
		  AND s.revoked_at IS NULL`,
		spaceID, reason)
	if err != nil {
		return 0, unavailable(err)
	}
	return tag.RowsAffected(), nil
}

// RevokeAllForAccount отзывает все действующие сессии аккаунта через пул.
func (s *Service) RevokeAllForAccount(ctx context.Context, accountID, reason string) (int64, error) {
	return RevokeAllForAccount(ctx, s.pool, accountID, reason)
}

// RevokeAllForSpace отзывает все действующие сессии участников пространства.
func (s *Service) RevokeAllForSpace(ctx context.Context, spaceID, reason string) (int64, error) {
	return RevokeAllForSpace(ctx, s.pool, spaceID, reason)
}

// Cleanup удаляет строки, которые истекли или были отозваны достаточно давно.
// Отзыв не удаляет строку сразу: окно retention сохраняет отличие отзыва от
// истечения для будущего аудита.
func (s *Service) Cleanup(ctx context.Context) (int64, error) {
	now := s.Now()
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM sessions
		WHERE absolute_expires_at <= $1::timestamptz - make_interval(secs => $2)
		   OR last_seen_at <= $1::timestamptz - make_interval(secs => $3)
		   OR (revoked_at IS NOT NULL
		       AND revoked_at <= $1::timestamptz - make_interval(secs => $2))`,
		now, CleanupRetention.Seconds(), (IdleTimeout + CleanupRetention).Seconds())
	if err != nil {
		return 0, unavailable(err)
	}
	return tag.RowsAffected(), nil
}

func effectiveScope(principal Principal) string {
	if principal.SessionScope == ScopeExportOnly || principal.AccountState != "active" {
		return ScopeExportOnly
	}
	if principal.MembershipID == "" {
		return ScopeExportOnly
	}
	switch principal.SpaceState {
	case "active", "pending_deletion":
		return ScopeFull
	default:
		return ScopeExportOnly
	}
}

func validateReason(reason string) error {
	if reason == "" {
		return errors.New("не указана причина отзыва сессии")
	}
	return nil
}

func randomToken() (string, error) {
	buffer := make([]byte, TokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", errors.New("источник случайных чисел недоступен")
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
		return fmt.Errorf("%w: код %s: %s", ErrUnavailable, pgErr.Code, pgErr.Message)
	}
	return ErrUnavailable
}
