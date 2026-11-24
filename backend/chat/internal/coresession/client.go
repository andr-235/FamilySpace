// Package coresession проверяет пользовательскую сессию Chat через внутренний
// маршрут Core API.
//
// Результат не кэшируется: каждый защищённый запрос Chat выполняет новый вызов
// Core API, поэтому немедленный отзыв сессии действует без ожидания TTL.
package coresession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ValidatePath — внутренний маршрут Core API.
	ValidatePath = "/_internal/v1/sessions/validate"
	// SecretHeader — заголовок сервисного секрета. Секрет не передаётся в URL,
	// cookie или тело.
	SecretHeader = "X-Internal-Secret"

	// DefaultTimeout ограничивает один внутренний вызов, включая ожидание
	// заголовков и чтение тела.
	DefaultTimeout = 5 * time.Second
	// DefaultMaxResponseBytes ограничивает ответ Core API: минимальный контракт
	// занимает около 200 байт, запас нужен только для форматирования.
	DefaultMaxResponseBytes = 8 << 10
)

var (
	// ErrInvalidSession — пользовательская сессия отсутствует, просрочена или
	// отозвана.
	ErrInvalidSession = errors.New("сессия недействительна")
	// ErrForbidden — сессия действительна, но не даёт доступа к пространству
	// (export_only).
	ErrForbidden = errors.New("доступ к пространству запрещён")
	// ErrServiceAuth — Core API отверг сервисный секрет. Это ошибка
	// конфигурации Chat, а не недействительная сессия пользователя.
	ErrServiceAuth = errors.New("сервисная авторизация Chat → Core не пройдена")
	// ErrUnavailable — Core API недоступен, не ответил вовремя или вернул
	// неожиданный ответ.
	ErrUnavailable = errors.New("Core API недоступен")
)

// Result — проверенная сессия. Полей ровно столько, сколько разрешает
// внутренний контракт; персональных данных здесь нет.
type Result struct {
	AccountID string
	SpaceID   string
	Role      string
	ExpiresAt time.Time
}

// Options настраивают таймаут, предел ответа и источник времени. Нулевые
// значения заменяются значениями по умолчанию.
type Options struct {
	Timeout          time.Duration
	MaxResponseBytes int64
	// Now подменяет текущее время в тестах срока действия. nil — time.Now.
	Now func() time.Time
}

// Client выполняет внутренние вызовы Core API. Он не хранит результаты
// проверки и не имеет локального состояния сессий.
type Client struct {
	endpoint         string
	secret           string
	httpClient       *http.Client
	maxResponseBytes int64
	now              func() time.Time
}

// New создаёт клиент с параметрами по умолчанию.
func New(baseURL, secret string) (*Client, error) {
	return NewWithOptions(baseURL, secret, Options{})
}

// NewWithOptions создаёт клиент с явными параметрами. Ошибка не содержит
// сервисный секрет.
func NewWithOptions(baseURL, secret string, options Options) (*Client, error) {
	endpoint, err := validateEndpoint(baseURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("не задан сервисный секрет внутреннего маршрута")
	}
	if options.Timeout <= 0 {
		options.Timeout = DefaultTimeout
	}
	if options.MaxResponseBytes <= 0 {
		options.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if options.Now == nil {
		options.Now = time.Now
	}

	transport := &http.Transport{
		// Внутренний вызов не должен уходить через прокси из окружения.
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   options.Timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   options.Timeout,
		ResponseHeaderTimeout: options.Timeout,
	}

	return &Client{
		endpoint: endpoint,
		secret:   secret,
		httpClient: &http.Client{
			Timeout:   options.Timeout,
			Transport: transport,
			// Редирект не выполняется: сервисный секрет не должен уйти на
			// другой адрес даже если Core API или промежуточный сервер его
			// вернёт.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxResponseBytes: options.MaxResponseBytes,
		now:              options.Now,
	}, nil
}

// Validate выполняет новый запрос проверки на каждом вызове. Контекст
// вызывающего ограничивает вызов вместе с таймаутом клиента.
func (c *Client) Validate(ctx context.Context, token string) (Result, error) {
	if c == nil || c.httpClient == nil {
		return Result{}, ErrUnavailable
	}
	if token == "" {
		return Result{}, ErrInvalidSession
	}

	body, err := json.Marshal(validateRequest{SessionToken: token})
	if err != nil {
		return Result{}, ErrUnavailable
	}

	requestCtx, cancel := context.WithTimeout(ctx, c.httpClient.Timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{}, ErrUnavailable
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(SecretHeader, c.secret)
	// Cookie пользователя сюда не копируется: токен передаётся в теле, а
	// браузерные cookie к внутреннему вызову не относятся.

	response, err := c.httpClient.Do(request)
	if err != nil {
		// Ошибка транспорта может содержать адрес, но не секрет и не токен.
		return Result{}, fmt.Errorf("%w: %s", ErrUnavailable, transportErrorKind(err))
	}
	defer func() { _ = response.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(response.Body, c.maxResponseBytes+1))
	if err != nil {
		return Result{}, ErrUnavailable
	}
	if int64(len(data)) > c.maxResponseBytes {
		return Result{}, ErrUnavailable
	}

	switch response.StatusCode {
	case http.StatusOK:
		return parseSuccess(data, c.now())
	case http.StatusUnauthorized:
		code, ok := parseErrorCode(data)
		if !ok {
			return Result{}, ErrUnavailable
		}
		switch code {
		case "invalid_service_secret":
			return Result{}, ErrServiceAuth
		case "unauthenticated":
			return Result{}, ErrInvalidSession
		default:
			return Result{}, ErrUnavailable
		}
	case http.StatusForbidden:
		if code, ok := parseErrorCode(data); ok && code == "forbidden" {
			return Result{}, ErrForbidden
		}
		return Result{}, ErrUnavailable
	default:
		// 5xx, редирект и любой неожиданный код не дают доступа. Тело чужой
		// ошибки не возвращается вызывающему коду.
		return Result{}, ErrUnavailable
	}
}

type validateRequest struct {
	SessionToken string `json:"session_token"`
}

type validateResponse struct {
	AccountID string `json:"account_id"`
	SpaceID   string `json:"space_id"`
	Role      string `json:"role"`
	ExpiresAt string `json:"expires_at"`
}

type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// parseSuccess строго проверяет структуру ответа: ровно один JSON-объект,
// только известные поля, уникальные ключи, идентификаторы в формате UUID,
// допустимая роль и срок в будущем. Любое отклонение — ErrUnavailable: Chat не
// выдаёт доступ по некорректному ответу Core API.
func parseSuccess(data []byte, now time.Time) (Result, error) {
	if err := checkUniqueJSONKeys(data); err != nil {
		return Result{}, ErrUnavailable
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var payload validateResponse
	if err := decoder.Decode(&payload); err != nil {
		return Result{}, ErrUnavailable
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Result{}, ErrUnavailable
	}
	if !canonicalUUID(payload.AccountID) || !canonicalUUID(payload.SpaceID) {
		return Result{}, ErrUnavailable
	}
	if payload.Role != "owner" && payload.Role != "member" {
		return Result{}, ErrUnavailable
	}
	expiresAt, err := time.Parse(time.RFC3339, payload.ExpiresAt)
	if err != nil {
		return Result{}, ErrUnavailable
	}
	if !expiresAt.After(now) {
		// Просроченный срок в успешном ответе — дефект, а не действующая
		// сессия: доступ не выдаётся.
		return Result{}, ErrUnavailable
	}
	return Result{
		AccountID: payload.AccountID,
		SpaceID:   payload.SpaceID,
		Role:      payload.Role,
		ExpiresAt: expiresAt.UTC(),
	}, nil
}

// checkUniqueJSONKeys отклоняет повторяющиеся ключи на любом уровне вложенности.
// encoding/json молча берёт последнее значение, поэтому дубликат нужно найти до
// разбора структуры.
func checkUniqueJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := scanJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("после JSON-объекта есть лишние данные")
	}
	return nil
}

// scanJSONValue рекурсивно проверяет уникальность ключей объектов.
func scanJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("ключ JSON-объекта не является строкой")
			}
			if _, duplicate := seen[key]; duplicate {
				return errors.New("повторяющийся ключ JSON-объекта")
			}
			seen[key] = struct{}{}
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return errors.New("неожиданный разделитель JSON")
	}
}

// canonicalUUID проверяет каноническую форму UUID (8-4-4-4-12 hex). Модель Core
// использует UUID для account_id и space_id, поэтому строка иной формы — дефект
// ответа, а не идентификатор.
func canonicalUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		switch index {
		case 8, 13, 18, 23:
			if character != '-' {
				return false
			}
		default:
			if !isHex(character) {
				return false
			}
		}
	}
	return true
}

func isHex(character byte) bool {
	return character >= '0' && character <= '9' ||
		character >= 'a' && character <= 'f' ||
		character >= 'A' && character <= 'F'
}

// parseErrorCode читает только машинный код ошибки. Остальное тело не
// используется и не возвращается клиенту Chat.
func parseErrorCode(data []byte) (string, bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var payload errorResponse
	if err := decoder.Decode(&payload); err != nil {
		return "", false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", false
	}
	if payload.Code == "" {
		return "", false
	}
	return payload.Code, true
}

func validateEndpoint(baseURL string) (string, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return "", errors.New("не задан адрес Core API")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("адрес Core API не является корректным URL")
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return "", errors.New("адрес Core API должен использовать http или https")
	}
	if parsed.Hostname() == "" {
		return "", errors.New("адрес Core API не указывает хост")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("адрес Core API должен содержать только схему, хост и порт")
	}
	return strings.TrimRight(parsed.String(), "/") + ValidatePath, nil
}

// transportErrorKind классифицирует ошибку транспорта без вывода адреса,
// заголовков и тела. Классификация нужна только для журнала.
func transportErrorKind(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	return "transport"
}
