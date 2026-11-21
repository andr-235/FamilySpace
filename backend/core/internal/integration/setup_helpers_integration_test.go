//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/setup"
)

const (
	// setupTestHost и setupTestOrigin — единственная production-точка входа
	// allowlist; тестовый сервер слушает другой порт, поэтому Host задаётся
	// явно.
	setupTestHost   = "127.0.0.1:8080"
	setupTestOrigin = "http://127.0.0.1:8080"

	setupTestLogin    = "owner"
	setupTestName     = "Владелец"
	setupTestPassword = "correct horse battery staple"
)

// testClock управляет окном ограничителя попыток в тестах.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(duration)
}

// setupEnvironment — изолированная схема, реальный PostgreSQL, HTTP-обработчик
// Core API и клиент с cookie jar.
type setupEnvironment struct {
	schema  migratedSchema
	pool    *pgxpool.Pool
	server  *httptest.Server
	client  *http.Client
	logs    *syncBuffer
	clock   *testClock
	limiter *httpapi.SetupLimiter
	service *setup.Service
}

// newSetupEnvironment создаёт пустую схему с production-миграциями и поднимает
// обработчик на httptest.
func newSetupEnvironment(t *testing.T) *setupEnvironment {
	t.Helper()
	return newSetupEnvironmentOn(t, newMigratedSchema(t))
}

// newSetupEnvironmentOn поднимает окружение на уже существующей схеме: так
// проверяется поведение после перезапуска процесса без состояния в памяти.
func newSetupEnvironmentOn(t *testing.T, schema migratedSchema) *setupEnvironment {
	t.Helper()
	return newSetupEnvironmentLimited(t, schema, httpapi.SetupAttemptLimit)
}

// newSetupEnvironmentLimited поднимает окружение с заданным лимитом попыток.
func newSetupEnvironmentLimited(t *testing.T, schema migratedSchema, attemptLimit int) *setupEnvironment {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	config, err := pgxpool.ParseConfig(schema.dsn)
	if err != nil {
		t.Fatalf("не удалось разобрать DSN тестовой схемы: %s", sanitized(err, schema.dsn))
	}
	// Конкурентный тест открывает несколько соединений одновременно.
	config.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatalf("не удалось создать пул тестовой схемы: %s", sanitized(err, schema.dsn))
	}
	t.Cleanup(pool.Close)

	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("тестовый пул не подключается: %s", sanitized(err, schema.dsn))
	}

	issuer, err := csrf.NewIssuer()
	if err != nil {
		t.Fatalf("csrf.NewIssuer() вернул ошибку: %v", err)
	}
	clock := &testClock{now: time.Now()}
	limiter := httpapi.NewSetupLimiter(attemptLimit, httpapi.SetupAttemptWindow, clock.Now)
	service := setup.New(pool)
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))

	checker := health.NewChecker(
		health.Check{Name: "database", Probe: pool.Ping},
		health.Check{Name: "storage", Probe: func(context.Context) error { return nil }},
	)
	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: "core-api", Version: "test", Commit: "test"},
		Checker: checker,
		Logger:  logger,
		Setup: &httpapi.SetupDeps{
			Service: service,
			Issuer:  issuer,
			Access:  httpapi.NewSetupAccess(nil),
			Limiter: limiter,
		},
	})

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("не удалось создать cookie jar: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &setupEnvironment{
		schema:  schema,
		pool:    pool,
		server:  server,
		client:  &http.Client{Jar: jar, Timeout: 30 * time.Second},
		logs:    logs,
		clock:   clock,
		limiter: limiter,
		service: service,
	}
}

// setupResponse — прочитанный ответ тестового сервера.
type setupResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r setupResponse) json(t *testing.T) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatalf("тело ответа не является JSON: %v (%q)", err, string(r.Body))
	}
	return body
}

func (r setupResponse) string(t *testing.T) string {
	t.Helper()
	return string(r.Body)
}

// defaultHost подставляет разрешённый production-Host, если тест не задал
// собственный. http.NewRequest заполняет Request.Host адресом тестового
// сервера, поэтому совпадение с URL.Host означает «не переопределён».
func defaultHost(request *http.Request) {
	if request.Host == "" || request.Host == request.URL.Host {
		request.Host = setupTestHost
	}
}

// request выполняет запрос с заданным Host и возвращает прочитанный ответ.
func (e *setupEnvironment) request(t *testing.T, request *http.Request) setupResponse {
	t.Helper()
	defaultHost(request)
	response, err := e.client.Do(request)
	if err != nil {
		t.Fatalf("запрос %s %s не выполнен: %v", request.Method, request.URL.Path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("тело ответа не прочитано: %v", err)
	}
	return setupResponse{Status: response.StatusCode, Header: response.Header, Body: body}
}

func (e *setupEnvironment) get(t *testing.T, path string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, e.server.URL+path, nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	return e.request(t, request)
}

func (e *setupEnvironment) post(t *testing.T, path, body string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, e.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	return e.request(t, request)
}

// fetchCSRF получает пару cookie + токен и запоминает токен.
func (e *setupEnvironment) fetchCSRF(t *testing.T) string {
	t.Helper()
	response := e.get(t, "/v1/setup/csrf")
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/setup/csrf вернул %d: %s", response.Status, response.string(t))
	}
	body := response.json(t)
	token, _ := body["csrf_token"].(string)
	if token == "" {
		t.Fatalf("ответ csrf не содержит токена: %v", body)
	}
	return token
}

// payload собирает тело POST /v1/setup.
func setupPayload(login, displayName, secret, csrfToken string) string {
	raw, err := json.Marshal(map[string]string{
		"csrf_token":   csrfToken,
		"login":        login,
		"display_name": displayName,
		"password":     secret,
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// performSetup выполняет успешную настройку с текущей CSRF-парой.
func (e *setupEnvironment) performSetup(t *testing.T, login, displayName, secret string) setupResponse {
	t.Helper()
	token := e.fetchCSRF(t)
	return e.post(t, "/v1/setup", setupPayload(login, displayName, secret, token))
}

// counts читает фактическое состояние таблиц.
func (e *setupEnvironment) counts(t *testing.T) (spaces, accounts, memberships, sessions int) {
	t.Helper()
	return e.count(t, "spaces"), e.count(t, "accounts"), e.count(t, "memberships"), e.count(t, "sessions")
}

func (e *setupEnvironment) count(t *testing.T, table string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn, "SELECT count(*) FROM "+table)
}

// ownerRow — состояние владельца после настройки.
type ownerRow struct {
	SpaceID          string
	SpaceState       string
	OwnerMembership  string
	MembershipID     string
	MembershipSpace  string
	Slot             int
	MembershipState  string
	AuthorAlias      string
	AccountLogin     string
	AccountName      string
	AccountState     string
	PasswordHash     []byte
	PasswordChanged  time.Time
	MembershipsCount int
}

func (e *setupEnvironment) readOwner(t *testing.T) ownerRow {
	t.Helper()
	ctx := testContext(t)

	var row ownerRow
	err := e.schema.conn.QueryRow(ctx, `
		SELECT s.id, s.state, s.owner_membership_id, m.id, m.space_id, m.slot, m.state,
		       m.author_alias, a.login, a.display_name, a.state,
		       a.password_hash, a.password_changed_at,
		       (SELECT count(*) FROM memberships WHERE state = 'active')
		FROM spaces s
		JOIN memberships m ON m.id = s.owner_membership_id
		JOIN accounts a ON a.id = m.account_id
		WHERE s.state <> 'purged'`).Scan(
		&row.SpaceID, &row.SpaceState, &row.OwnerMembership, &row.MembershipID, &row.MembershipSpace,
		&row.Slot, &row.MembershipState, &row.AuthorAlias, &row.AccountLogin,
		&row.AccountName, &row.AccountState, &row.PasswordHash, &row.PasswordChanged,
		&row.MembershipsCount,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать владельца: %v", err)
	}
	return row
}

// assertNoSecrets проверяет отсутствие пароля, его хеша и токена сессии в
// тексте. Значения в сообщении не выводятся.
func assertNoSensitiveValues(t *testing.T, label, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(text, secret) {
			t.Errorf("%s содержит секретное значение", label)
			return
		}
	}
}

func sessionCookie(t *testing.T, response setupResponse) string {
	t.Helper()
	for _, cookie := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(cookie, "fs_session=") {
			value := strings.TrimPrefix(strings.SplitN(cookie, ";", 2)[0], "fs_session=")
			return value
		}
	}
	t.Fatalf("ответ не содержит cookie сессии: %v", response.Header.Values("Set-Cookie"))
	return ""
}

func bodyContains(response setupResponse, value string) bool {
	return bytes.Contains(response.Body, []byte(value))
}
