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

	"github.com/andr-235/familyspace/core/internal/accountpurge"
	"github.com/andr-235/familyspace/core/internal/auditretention"
	"github.com/andr-235/familyspace/core/internal/auth"
	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/invitation"
	"github.com/andr-235/familyspace/core/internal/membership"
	"github.com/andr-235/familyspace/core/internal/notification"
	"github.com/andr-235/familyspace/core/internal/ownership"
	"github.com/andr-235/familyspace/core/internal/ratelimit"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/setup"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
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

	// setupInternalSecret — сервисный секрет внутреннего маршрута в тестовом
	// окружении. Значение не является production-секретом.
	setupInternalSecret = "local-only-internal-secret-integration-0123456789"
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
	schema          migratedSchema
	pool            *pgxpool.Pool
	server          *httptest.Server
	client          *http.Client
	logs            *syncBuffer
	clock           *testClock
	limiter         *httpapi.SetupLimiter
	service         *setup.Service
	sessions        *session.Service
	authService     *auth.Service
	recoveryService *recovery.Service
	invitations     *invitation.Service
	ownerships      *ownership.Service
	memberships     *membership.Service
	notifications   *notification.Service
	exports         *export.Service
	deletions       *spacedeletion.Service
	purge           *accountpurge.Service
	audit           *auditretention.Service
	exportPrefix    string
	objectStore     *storage.Client
	issuer          *csrf.Issuer
	authLimiter     *ratelimit.Limiter
	recoveryLimiter *ratelimit.Limiter
	// ownerCSRF — CSRF текущей сессии владельца после setUpOwner.
	ownerCSRF string
}

// exportSetup описывает тестовую конфигурацию экспорта: пределы выполнения,
// уникальный префикс бакета и необязательную обёртку хранилища для имитации
// отказов S3.
type exportSetup struct {
	options      export.Options
	wrap         func(*storage.Client) export.ObjectStore
	prefix       string
	attemptLimit int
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
	return newSetupEnvironmentWith(t, schema, attemptLimit, &testClock{now: time.Now()}, nil, nil)
}

// newSetupEnvironmentOnClock поднимает окружение на существующей схеме с
// заданными часами. Часы общие для сессий, CSRF и ограничителей.
func newSetupEnvironmentOnClock(t *testing.T, schema migratedSchema, clock *testClock) *setupEnvironment {
	t.Helper()
	return newSetupEnvironmentWith(t, schema, httpapi.SetupAttemptLimit, clock, nil, nil)
}

// newSetupEnvironmentWithIssuerClock создаёт окружение, у которого срок
// доавторизационной CSRF-пары зависит от тестовых часов.
func newSetupEnvironmentWithIssuerClock(t *testing.T) *setupEnvironment {
	t.Helper()
	clock := &testClock{now: time.Now()}
	return newSetupEnvironmentWith(t, newMigratedSchema(t), httpapi.SetupAttemptLimit, clock, clock.Now, nil)
}

// newSetupEnvironmentWithExport поднимает окружение с реальным S3-клиентом и
// маршрутами экспорта. Остальные интеграционные тесты S3-конфигурацию не
// требуют и работают без сетевых объектных операций.
func newSetupEnvironmentWithExport(t *testing.T) *setupEnvironment {
	t.Helper()
	return newExportEnvironment(t, export.DefaultOptions(), nil)
}

// newSetupEnvironmentWithExportAttemptLimit поднимает окружение экспорта с
// явным пределом создания на аккаунт. Тесты формата и сроков полномочий
// создают больше архивов, чем допускает продуктовый предел.
func newSetupEnvironmentWithExportAttemptLimit(t *testing.T, limit int) *setupEnvironment {
	t.Helper()
	return newExportEnvironmentLimited(t, export.DefaultOptions(), nil, limit)
}

// newSetupEnvironmentWithExportOptions поднимает окружение экспорта с явными
// пределами выполнения.
func newSetupEnvironmentWithExportOptions(t *testing.T, options export.Options) *setupEnvironment {
	t.Helper()
	return newExportEnvironment(t, options, nil)
}

// newSetupEnvironmentWithExportStore поднимает окружение экспорта, в котором
// хранилище обёрнуто для имитации отказа или обрыва передачи.
func newSetupEnvironmentWithExportStore(t *testing.T,
	wrap func(*storage.Client) export.ObjectStore,
) *setupEnvironment {
	t.Helper()
	return newExportEnvironment(t, export.DefaultOptions(), wrap)
}

func newExportEnvironment(t *testing.T, options export.Options,
	wrap func(*storage.Client) export.ObjectStore,
) *setupEnvironment {
	t.Helper()
	return newExportEnvironmentLimited(t, options, wrap, export.CreateAttemptLimit)
}

func newExportEnvironmentLimited(t *testing.T, options export.Options,
	wrap func(*storage.Client) export.ObjectStore, attemptLimit int,
) *setupEnvironment {
	t.Helper()
	return newExportEnvironmentOnSchema(t, newMigratedSchema(t), options, wrap, attemptLimit)
}

// newExportEnvironmentOnSchema поднимает окружение экспорта на готовой схеме.
// Отдельная функция нужна фикстуре, которая заранее меняет только собственную
// временную схему и не должна получать стандартную.
func newExportEnvironmentOnSchema(t *testing.T, schema migratedSchema, options export.Options,
	wrap func(*storage.Client) export.ObjectStore, attemptLimit int,
) *setupEnvironment {
	t.Helper()
	if options.ObjectKeyPrefix == "" {
		options.ObjectKeyPrefix = "exports/fs_it-" + randomSuffix(t) + "/"
	}
	if !strings.HasSuffix(options.ObjectKeyPrefix, "/") {
		options.ObjectKeyPrefix += "/"
	}
	prefix := options.ObjectKeyPrefix
	env := newSetupEnvironmentWith(t, schema, httpapi.SetupAttemptLimit,
		&testClock{now: time.Now()}, nil, &exportSetup{
			options:      options,
			wrap:         wrap,
			prefix:       prefix,
			attemptLimit: attemptLimit,
		})
	return env
}

func newSetupEnvironmentWith(t *testing.T, schema migratedSchema, attemptLimit int,
	clock *testClock, issuerNow func() time.Time, exportSetup *exportSetup,
) *setupEnvironment {
	t.Helper()
	if clock == nil {
		clock = &testClock{now: time.Now()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	config, err := pgxpool.ParseConfig(schema.dsn)
	if err != nil {
		t.Fatalf("не удалось разобрать DSN тестовой схемы: %s", sanitized(err, schema.dsn))
	}
	// Конкурентные тесты открывают несколько соединений одновременно.
	config.MaxConns = 16
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatalf("не удалось создать пул тестовой схемы: %s", sanitized(err, schema.dsn))
	}
	t.Cleanup(pool.Close)

	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("тестовый пул не подключается: %s", sanitized(err, schema.dsn))
	}

	var issuer *csrf.Issuer
	if issuerNow != nil {
		issuer, err = csrf.NewIssuerWithClock(issuerNow)
	} else {
		issuer, err = csrf.NewIssuer()
	}
	if err != nil {
		t.Fatalf("csrf.NewIssuer() вернул ошибку: %v", err)
	}

	limiter := httpapi.NewSetupLimiter(attemptLimit, httpapi.SetupAttemptWindow, clock.Now)
	service := setup.New(pool)
	sessions := session.NewWithClock(pool, clock.Now)
	authService := auth.New(pool, sessions)
	authLimiter := ratelimit.New(httpapi.LoginAttemptLimit, httpapi.LoginAttemptWindow, clock.Now)
	recoveryService := recovery.New(pool)
	recoveryLimiter := ratelimit.New(httpapi.RecoveryAttemptLimit, httpapi.RecoveryAttemptWindow, clock.Now)
	invitationService := invitation.NewWithClock(pool, clock.Now)
	ownershipService := ownership.NewWithClock(pool, clock.Now)
	membershipService := membership.NewWithClock(pool, clock.Now)
	notificationService := notification.New(pool)
	access := httpapi.NewSetupAccess(nil)
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))

	var (
		objectStore   *storage.Client
		exportService *export.Service
		exportLimiter *ratelimit.Limiter
		exportPrefix  string
		objectWriter  export.ObjectStore
	)
	if exportSetup != nil {
		objectStore, err = storage.New(s3Config(t))
		if err != nil {
			t.Fatalf("клиент хранилища для экспорта не создан: %v", err)
		}
		exportPrefix = exportSetup.prefix
		var store export.ObjectStore = objectStore
		if exportSetup.wrap != nil {
			store = exportSetup.wrap(objectStore)
		}
		objectWriter = store
		exportService = export.NewWithOptions(pool, store, clock.Now, exportSetup.options)
		limit := exportSetup.attemptLimit
		if limit <= 0 {
			limit = export.CreateAttemptLimit
		}
		exportLimiter = ratelimit.New(limit, export.CreateAttemptWindow, clock.Now)
		// Тестовые схемы делят бакет с рабочим стеком. Уникальный префикс
		// ограничивает сверку и очистку только объектами этого теста.
		prefix := exportSetup.prefix
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			items, err := objectStore.ListObjects(ctx, prefix)
			if err != nil {
				return
			}
			for _, item := range items {
				_ = objectStore.DeleteObject(ctx, item.Key)
			}
		})
	}

	checker := health.NewChecker(
		health.Check{Name: "database", Probe: pool.Ping},
		health.Check{Name: "storage", Probe: func(context.Context) error { return nil }},
	)

	deletionOptions := spacedeletion.DefaultOptions()
	if exportPrefix != "" {
		deletionOptions.ObjectPrefix = exportPrefix
	}
	var deletionObjects spacedeletion.ObjectStore
	if objectWriter != nil {
		deletionObjects = objectWriter
	}
	deletionService := spacedeletion.NewWithOptions(pool, deletionObjects, clock.Now, deletionOptions)

	// Очистка аккаунтов использует тот же префикс бакета и, при наличии,
	// обёрнутое хранилище теста: отказы S3 проверяются без подмены PostgreSQL.
	purgeOptions := accountpurge.DefaultOptions()
	if exportPrefix != "" {
		purgeOptions.ObjectPrefix = exportPrefix
	}
	var purgeObjects accountpurge.ObjectStore
	if objectWriter != nil {
		purgeObjects = objectWriter
	}
	accountPurgeService := accountpurge.NewWithOptions(pool, purgeObjects, clock.Now, purgeOptions)
	auditRetentionService := auditretention.NewWithOptions(pool, clock.Now, auditretention.DefaultOptions())
	deps := httpapi.Deps{
		Info:    httpapi.Info{Service: "core-api", Version: "test", Commit: "test"},
		Checker: checker,
		Logger:  logger,
		Setup: &httpapi.SetupDeps{
			Service:  service,
			Sessions: sessions,
			Issuer:   issuer,
			Access:   access,
			Limiter:  limiter,
		},
		Auth: &httpapi.AuthDeps{
			Service:         authService,
			Sessions:        sessions,
			Issuer:          issuer,
			Access:          access,
			Limiter:         authLimiter,
			Recovery:        recoveryService,
			RecoveryLimiter: recoveryLimiter,
		},
		Invitation: &httpapi.InvitationDeps{
			Service:  invitationService,
			Sessions: sessions,
		},
		Ownership: &httpapi.OwnershipDeps{
			Service: ownershipService,
		},
		Membership: &httpapi.MembershipDeps{
			Service: membershipService,
		},
		Notification: &httpapi.NotificationDeps{
			Service: notificationService,
		},
		Deletion: &httpapi.DeletionDeps{
			Service: deletionService,
		},
		Internal: &httpapi.InternalDeps{
			Sessions: sessions,
			Secret:   setupInternalSecret,
		},
	}
	if exportService != nil {
		deps.Export = &httpapi.ExportDeps{Service: exportService, Limiter: exportLimiter}
	}
	handler := httpapi.NewHandler(deps)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("не удалось создать cookie jar: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &setupEnvironment{
		schema:          schema,
		pool:            pool,
		server:          server,
		client:          &http.Client{Jar: jar, Timeout: 30 * time.Second},
		logs:            logs,
		clock:           clock,
		limiter:         limiter,
		service:         service,
		sessions:        sessions,
		authService:     authService,
		recoveryService: recoveryService,
		invitations:     invitationService,
		ownerships:      ownershipService,
		memberships:     membershipService,
		notifications:   notificationService,
		exports:         exportService,
		deletions:       deletionService,
		purge:           accountPurgeService,
		audit:           auditRetentionService,
		exportPrefix:    exportPrefix,
		objectStore:     objectStore,
		issuer:          issuer,
		authLimiter:     authLimiter,
		recoveryLimiter: recoveryLimiter,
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

// request выполняет запрос клиентом окружения с заданным Host.
func (e *setupEnvironment) request(t *testing.T, request *http.Request) setupResponse {
	t.Helper()
	return e.do(t, e.client, request)
}

// do выполняет запрос указанным клиентом и возвращает прочитанный ответ.
func (e *setupEnvironment) do(t *testing.T, client *http.Client, request *http.Request) setupResponse {
	t.Helper()
	defaultHost(request)
	response, err := client.Do(request)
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

// newClient создаёт отдельный cookie jar: так проверяются несколько
// независимых сессий и повторный вход.
func (e *setupEnvironment) newClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("не удалось создать cookie jar: %v", err)
	}
	return &http.Client{Jar: jar, Timeout: 30 * time.Second}
}

func (e *setupEnvironment) getAs(t *testing.T, client *http.Client, path string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, e.server.URL+path, nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	return e.do(t, client, request)
}

// postAs отправляет JSON с обязательным Origin. csrfHeader необязателен:
// доавторизационные запросы передают токен в теле, сессионные — заголовком.
func (e *setupEnvironment) postAs(t *testing.T, client *http.Client, path, body, csrfHeader string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, e.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	if csrfHeader != "" {
		request.Header.Set(session.CSRFHeader, csrfHeader)
	}
	return e.do(t, client, request)
}

// fetchAuthCSRF получает доавторизационную пару для входа.
func (e *setupEnvironment) fetchAuthCSRF(t *testing.T, client *http.Client) string {
	t.Helper()
	response := e.getAs(t, client, "/v1/auth/csrf")
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/auth/csrf вернул %d: %s", response.Status, response.string(t))
	}
	token, _ := response.json(t)["csrf_token"].(string)
	if token == "" {
		t.Fatalf("ответ /v1/auth/csrf не содержит токена: %s", response.string(t))
	}
	return token
}

// login выполняет вход указанным клиентом с новой доавторизационной парой.
func (e *setupEnvironment) login(t *testing.T, client *http.Client, login, secret string) setupResponse {
	t.Helper()
	return e.loginWithCSRF(t, client, e.fetchAuthCSRF(t, client), login, secret)
}

// loginWithCSRF выполняет вход с явно заданным доавторизационным токеном.
func (e *setupEnvironment) loginWithCSRF(t *testing.T, client *http.Client, csrfToken, login, secret string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"csrf_token": csrfToken,
		"login":      login,
		"password":   secret,
	})
	if err != nil {
		t.Fatalf("тело входа не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/auth/login", string(body), "")
}

// loginOK выполняет успешный вход и возвращает ответ и CSRF сессии.
func (e *setupEnvironment) loginOK(t *testing.T, client *http.Client) (setupResponse, string) {
	t.Helper()
	response := e.login(t, client, setupTestLogin, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("POST /v1/auth/login вернул %d: %s", response.Status, response.string(t))
	}
	csrfToken, _ := response.json(t)["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("ответ входа не содержит CSRF сессии: %s", response.string(t))
	}
	return response, csrfToken
}

func (e *setupEnvironment) meAs(t *testing.T, client *http.Client) setupResponse {
	t.Helper()
	return e.getAs(t, client, "/v1/me")
}

func (e *setupEnvironment) logoutAs(t *testing.T, client *http.Client, csrfToken string) setupResponse {
	t.Helper()
	return e.postAs(t, client, "/v1/auth/logout", "", csrfToken)
}

func (e *setupEnvironment) changePasswordAs(t *testing.T, client *http.Client, csrfToken, current, next string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"current_password": current,
		"new_password":     next,
	})
	if err != nil {
		t.Fatalf("тело смены пароля не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/auth/password", string(body), csrfToken)
}

// requestWithCookie выполняет запрос без cookie jar: так проверяется сессия
// после перезапуска, когда клиент обращается к новому экземпляру сервера.
func (e *setupEnvironment) requestWithCookie(t *testing.T, method, path, token, csrfToken, body string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(method, e.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.AddCookie(&http.Cookie{Name: session.CookieName, Value: token})
	if method != http.MethodGet {
		request.Header.Set("Origin", setupTestOrigin)
		request.Header.Set("Content-Type", "application/json")
	}
	if csrfToken != "" {
		request.Header.Set(session.CSRFHeader, csrfToken)
	}
	return e.do(t, &http.Client{Timeout: 30 * time.Second}, request)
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
	AccountID        string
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
		SELECT s.id, s.state, s.owner_membership_id, m.id, a.id, m.space_id, m.slot, m.state,
		       m.author_alias, a.login, a.display_name, a.state,
		       a.password_hash, a.password_changed_at,
		       (SELECT count(*) FROM memberships WHERE state = 'active')
		FROM spaces s
		JOIN memberships m ON m.id = s.owner_membership_id
		JOIN accounts a ON a.id = m.account_id
		WHERE s.state <> 'purged'`).Scan(
		&row.SpaceID, &row.SpaceState, &row.OwnerMembership, &row.MembershipID, &row.AccountID,
		&row.MembershipSpace, &row.Slot, &row.MembershipState, &row.AuthorAlias, &row.AccountLogin,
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
	return responseCookie(t, response, session.CookieName)
}

func responseCookie(t *testing.T, response setupResponse, name string) string {
	t.Helper()
	prefix := name + "="
	for _, cookie := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(cookie, prefix) {
			return strings.TrimPrefix(strings.SplitN(cookie, ";", 2)[0], prefix)
		}
	}
	t.Fatalf("ответ не содержит cookie %s: %v", name, response.Header.Values("Set-Cookie"))
	return ""
}

func bodyContains(response setupResponse, value string) bool {
	return bytes.Contains(response.Body, []byte(value))
}
