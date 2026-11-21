// Package csrf выдаёт доавторизационную пару cookie + токен для мастера
// настройки, входа и будущей активации приглашения по ADR 0007 и ADR 0013.
//
// Пара не хранится в базе: cookie содержит случайный идентификатор и время
// выдачи, а токен — HMAC этого значения на ключе процесса. Проверка требует
// одновременно cookie и токен, поэтому украденный токен без cookie бесполезен,
// а подделанная cookie не даёт вычислить правильный токен. Ключ живёт в памяти
// процесса: после перезапуска Core API выданные ранее пары перестают
// приниматься, и клиент запрашивает новую.
package csrf

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	// CookieName — имя cookie доавторизационной пары.
	CookieName = "fs_csrf"

	// TTL ограничивает срок жизни пары. Срок проверяется на сервере по
	// времени выдачи, закодированному в cookie.
	TTL = 15 * time.Minute

	identifierLength = 32
	keyLength        = 32
	// clockSkew допускает небольшое расхождение, если cookie выдана чуть
	// раньше серверных часов.
	clockSkew = time.Minute
)

// ErrInvalid — единственный ответ на любую проблему пары: подпись, срок,
// формат. Причина наружу не различается.
var ErrInvalid = errors.New("csrf-токен недействителен")

// Issuer выдаёт и проверяет доавторизационные пары.
type Issuer struct {
	key [keyLength]byte
	now func() time.Time
}

// NewIssuer создаёт издателя со случайным ключом процесса.
func NewIssuer() (*Issuer, error) {
	return NewIssuerWithClock(time.Now)
}

// NewIssuerWithClock создаёт издателя с заданными часами. Часы нужны, чтобы
// проверять пятнадцатиминутный срок пары контролируемо.
func NewIssuerWithClock(now func() time.Time) (*Issuer, error) {
	if now == nil {
		now = time.Now
	}
	issuer := &Issuer{now: now}
	if _, err := rand.Read(issuer.key[:]); err != nil {
		return nil, errors.New("источник случайных чисел недоступен")
	}
	return issuer, nil
}

// Issue возвращает значение cookie и связанный с ним токен для тела ответа.
func (i *Issuer) Issue() (string, string, error) {
	identifier := make([]byte, identifierLength)
	if _, err := rand.Read(identifier); err != nil {
		return "", "", errors.New("источник случайных чисел недоступен")
	}

	value := base64.RawURLEncoding.EncodeToString(identifier) +
		"." + strconv.FormatInt(i.now().Unix(), 10)
	return value, i.sign(value), nil
}

// Verify проверяет формат, срок и подпись пары.
func (i *Issuer) Verify(value, token string) error {
	issuedAt, ok := parseValue(value)
	if !ok {
		return ErrInvalid
	}

	now := i.now()
	issued := time.Unix(issuedAt, 0)
	if issued.After(now.Add(clockSkew)) {
		return ErrInvalid
	}
	if now.Sub(issued) > TTL {
		return ErrInvalid
	}

	provided, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(provided) != sha256.Size {
		return ErrInvalid
	}
	expected, err := base64.RawURLEncoding.DecodeString(i.sign(value))
	if err != nil {
		return ErrInvalid
	}
	if !hmac.Equal(provided, expected) {
		return ErrInvalid
	}
	return nil
}

func (i *Issuer) sign(value string) string {
	mac := hmac.New(sha256.New, i.key[:])
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// parseValue разбирает "base64url(32 байта).unix".
func parseValue(value string) (int64, bool) {
	encoded, rawTime, ok := strings.Cut(value, ".")
	if !ok {
		return 0, false
	}
	identifier, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(identifier) != identifierLength {
		return 0, false
	}
	issuedAt, err := strconv.ParseInt(rawTime, 10, 64)
	if err != nil {
		return 0, false
	}
	return issuedAt, true
}
