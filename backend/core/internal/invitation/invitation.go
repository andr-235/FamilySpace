// Package invitation выпускает, отзывает и активирует одноразовые приглашения
// второго участника семейного пространства.
//
// В PostgreSQL хранится только SHA-256 токена. Сырой токен существует лишь в
// успешном ответе создания приглашения и в теле запроса активации; в журналы,
// ошибки и URL path/query он не попадает. Активация создаёт аккаунт, членство
// слота 2 и погашает приглашение одной транзакцией.
package invitation

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/andr-235/familyspace/core/internal/account"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/recovery"
)

const (
	// TokenBytes — размер случайного токена: 256 бит.
	TokenBytes = 32
	// TTL — срок действия приглашения: ровно 48 часов.
	TTL = 48 * time.Hour
	// TokenLength — длина токена в формате base64url без выравнивания.
	TokenLength = 43
)

var (
	// ErrNotOwner — действие доступно только текущему владельцу пространства.
	// Значение не различает чужое пространство, завершённое членство и
	// отсутствующую роль.
	ErrNotOwner = errors.New("действие доступно только владельцу пространства")
	// ErrSpaceNotActive — пространство находится не в состоянии active.
	ErrSpaceNotActive = errors.New("пространство неактивно")
	// ErrSpaceFull — оба слота уже заняты активными членствами.
	ErrSpaceFull = errors.New("в пространстве нет свободного места")
	// ErrCompositionLocked — незавершённая передача владения запрещает
	// изменение состава и приглашений.
	ErrCompositionLocked = errors.New("изменение состава приостановлено")
	// ErrInvitationInvalid — единый отказ для отсутствующего, использованного,
	// отозванного и просроченного приглашения.
	ErrInvitationInvalid = errors.New("приглашение недействительно")
	// ErrLoginUnavailable — логин уже занят существующим аккаунтом.
	ErrLoginUnavailable = errors.New("логин уже занят")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// Actor — проверенная сессия и её членство. Значения берутся из серверной
// сессии, но роль повторно проверяется по PostgreSQL внутри транзакции.
type Actor struct {
	AccountID    string
	MembershipID string
	SpaceID      string
}

// Created — выпущенное приглашение. Token — единственный экземпляр сырого
// секрета; в базе сохраняется только его SHA-256.
type Created struct {
	ID        string
	Token     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Activation — проверенные данные активации. Пароль передаётся как есть: ADR
// 0008 запрещает его нормализацию, а хеширование выполняет сервис.
type Activation struct {
	TokenHash   []byte
	Login       string
	DisplayName string
	Password    string
}

// Activated — строки, созданные одной транзакцией активации. RecoveryCodes —
// единственный экземпляр сырых кодов нового аккаунта.
type Activated struct {
	AccountID     string
	MembershipID  string
	SpaceID       string
	Login         string
	DisplayName   string
	AuthorAlias   string
	JoinedAt      time.Time
	RecoveryCodes []recovery.Code
}

// Current — действующее приглашение пространства без сырого токена.
type Current struct {
	Status    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Normalize проверяет формат токена, нормализует логин и отображаемое имя и
// проверяет пароль теми же правилами, что и первоначальная настройка.
func Normalize(token, login, displayName, secret string) (Activation, error) {
	tokenHash, ok := HashToken(token)
	if !ok {
		return Activation{}, errors.New("токен приглашения имеет неверный формат")
	}

	normalizedLogin, validLogin := account.NormalizeLogin(login)
	if !validLogin {
		return Activation{}, errors.New("логин должен содержать от 3 до 64 символов: латинские буквы, цифры, точку, дефис или подчёркивание")
	}

	normalizedName, err := account.NormalizeDisplayName(displayName)
	if err != nil {
		return Activation{}, err
	}

	if err := password.Validate(secret); err != nil {
		return Activation{}, err
	}

	return Activation{
		TokenHash:   tokenHash,
		Login:       normalizedLogin,
		DisplayName: normalizedName,
		Password:    secret,
	}, nil
}

// HashToken декодирует токен строгого формата base64url и возвращает его
// SHA-256. Неверная длина или посторонние символы отклоняются.
func HashToken(token string) ([]byte, bool) {
	if len(token) != TokenLength {
		return nil, false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != TokenBytes {
		return nil, false
	}
	sum := sha256.Sum256([]byte(token))
	return sum[:], true
}

// newToken создаёт 256-битный токен из криптографического источника.
func newToken() (string, error) {
	return newTokenFrom(rand.Reader)
}

func newTokenFrom(reader io.Reader) (string, error) {
	buffer := make([]byte, TokenBytes)
	if _, err := io.ReadFull(reader, buffer); err != nil {
		return "", fmt.Errorf("источник случайных чисел недоступен: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}
