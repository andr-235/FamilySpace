package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/chat/internal/health"
)

const (
	testService = "chat"
	testVersion = "test-version"
	testCommit  = "abc1234"
)

func newTestHandler(checker *health.Checker, logs *bytes.Buffer) http.Handler {
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	return NewHandler(Deps{
		Info:    Info{Service: testService, Version: testVersion, Commit: testCommit},
		Checker: checker,
		Logger:  logger,
	})
}

func doRequest(handler http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, nil)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func decodeBody(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("тело ответа не является JSON-объектом: %v (%q)", err, recorder.Body.String())
	}
	return body
}

// pendingDatabaseChecker соответствует текущему этапу 6.1: проверка объявлена,
// но не интегрирована.
func pendingDatabaseChecker() *health.Checker {
	return health.NewChecker(health.Pending("database"))
}

func integratedChecker(probe func(context.Context) error) *health.Checker {
	return health.NewChecker(health.Check{Name: "database", Probe: probe})
}

func TestRouteMatrix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		verify     func(t *testing.T, body map[string]any)
	}{
		{
			name:       "живость процесса",
			method:     http.MethodGet,
			path:       "/healthz",
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusOK)
				assertOnlyFields(t, body, "status")
			},
		},
		{
			name:       "готовность без интегрированной базы",
			method:     http.MethodGet,
			path:       "/readyz",
			wantStatus: http.StatusServiceUnavailable,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusDegraded)
				assertCheck(t, body, 0, "database", health.CheckNotIntegrated)
				assertOnlyFields(t, body, "status", "checks")
			},
		},
		{
			name:       "информация о сервисе",
			method:     http.MethodGet,
			path:       "/v1/info",
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "service", testService)
				assertField(t, body, "version", testVersion)
				assertField(t, body, "commit", testCommit)
				assertOnlyFields(t, body, "service", "version", "commit")
			},
		},
		{
			name:       "сводка состояния без интегрированной базы",
			method:     http.MethodGet,
			path:       "/v1/status",
			wantStatus: http.StatusServiceUnavailable,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "service", testService)
				assertField(t, body, "version", testVersion)
				assertField(t, body, "status", health.StatusDegraded)
				assertCheck(t, body, 0, "database", health.CheckNotIntegrated)
				assertOnlyFields(t, body, "service", "version", "status", "checks")
			},
		},
		{
			name:       "внешний префикс Chat не обслуживается",
			method:     http.MethodGet,
			path:       "/chat/v1/info",
			wantStatus: http.StatusNotFound,
			verify: func(t *testing.T, body map[string]any) {
				assertErrorBody(t, body, "not_found")
				assertNotField(t, body, "version")
			},
		},
		{
			name:       "префикс Core API не обслуживается",
			method:     http.MethodGet,
			path:       "/api/v1/info",
			wantStatus: http.StatusNotFound,
			verify: func(t *testing.T, body map[string]any) {
				assertErrorBody(t, body, "not_found")
			},
		},
		{
			name:       "неизвестный маршрут",
			method:     http.MethodGet,
			path:       "/unknown",
			wantStatus: http.StatusNotFound,
			verify: func(t *testing.T, body map[string]any) {
				assertErrorBody(t, body, "not_found")
			},
		},
		{
			name:       "метод не поддерживается на публичном маршруте",
			method:     http.MethodPost,
			path:       "/v1/info",
			wantStatus: http.StatusMethodNotAllowed,
			verify: func(t *testing.T, body map[string]any) {
				assertErrorBody(t, body, "method_not_allowed")
			},
		},
		{
			name:       "метод не поддерживается на пробе",
			method:     http.MethodPut,
			path:       "/healthz",
			wantStatus: http.StatusMethodNotAllowed,
			verify: func(t *testing.T, body map[string]any) {
				assertErrorBody(t, body, "method_not_allowed")
			},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			recorder := doRequest(newTestHandler(pendingDatabaseChecker(), &logs), test.method, test.path, nil)

			if recorder.Code != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d (%s)", recorder.Code, test.wantStatus, recorder.Body.String())
			}
			if contentType := recorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
				t.Fatalf("Content-Type = %q, ожидался JSON", contentType)
			}
			test.verify(t, decodeBody(t, recorder))

			if test.wantStatus == http.StatusMethodNotAllowed {
				if allow := recorder.Header().Get("Allow"); allow != http.MethodGet {
					t.Fatalf("Allow = %q, ожидался %q", allow, http.MethodGet)
				}
			}
		})
	}
}

// TestReadinessMatrix проверяет единое правило готовности для /readyz и
// /v1/status на контролируемых probe-функциях. Матрица показывает, что
// реальная проверка базы из задачи 6.2 подключается без изменения HTTP-слоя.
func TestReadinessMatrix(t *testing.T) {
	t.Parallel()

	probe := func(err error) func(context.Context) error {
		return func(context.Context) error { return err }
	}
	databaseErr := errors.New("PostgreSQL недоступен")

	tests := []struct {
		name       string
		checker    *health.Checker
		wantCode   int
		wantStatus string
		wantState  string
	}{
		{
			name:       "проверок нет",
			checker:    health.NewChecker(),
			wantCode:   http.StatusServiceUnavailable,
			wantStatus: health.StatusDegraded,
		},
		{
			name:       "проверка базы не интегрирована",
			checker:    pendingDatabaseChecker(),
			wantCode:   http.StatusServiceUnavailable,
			wantStatus: health.StatusDegraded,
			wantState:  health.CheckNotIntegrated,
		},
		{
			name:       "база доступна",
			checker:    integratedChecker(probe(nil)),
			wantCode:   http.StatusOK,
			wantStatus: health.StatusOK,
			wantState:  health.CheckOK,
		},
		{
			name:       "база недоступна",
			checker:    integratedChecker(probe(databaseErr)),
			wantCode:   http.StatusServiceUnavailable,
			wantStatus: health.StatusDegraded,
			wantState:  health.CheckFailed,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			handler := newTestHandler(test.checker, &logs)

			// Живость не зависит от состояния будущей базы.
			healthz := doRequest(handler, http.MethodGet, "/healthz", nil)
			if healthz.Code != http.StatusOK {
				t.Fatalf("/healthz вернул %d, ожидался 200", healthz.Code)
			}

			ready := doRequest(handler, http.MethodGet, "/readyz", nil)
			if ready.Code != test.wantCode {
				t.Fatalf("/readyz: код = %d, ожидался %d (%s)", ready.Code, test.wantCode, ready.Body.String())
			}
			readyBody := decodeBody(t, ready)
			assertField(t, readyBody, "status", test.wantStatus)
			if test.wantState != "" {
				assertCheck(t, readyBody, 0, "database", test.wantState)
			}

			status := doRequest(handler, http.MethodGet, "/v1/status", nil)
			if status.Code != test.wantCode {
				t.Fatalf("/v1/status: код = %d, ожидался %d (%s)", status.Code, test.wantCode, status.Body.String())
			}
			body := decodeBody(t, status)
			assertField(t, body, "status", test.wantStatus)
			if test.wantState != "" {
				assertCheck(t, body, 0, "database", test.wantState)
			}
			assertOnlyFields(t, body, "service", "version", "status", "checks")

			// Публичные ответы не должны раскрывать параметры подключения.
			for _, output := range []string{ready.Body.String(), status.Body.String()} {
				for _, secret := range []string{"postgres://", "postgresql://", "password", "CHAT_DATABASE_DSN"} {
					if strings.Contains(output, secret) {
						t.Fatalf("ответ раскрывает %q: %s", secret, output)
					}
				}
			}
		})
	}
}

func TestRequestID(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := newTestHandler(pendingDatabaseChecker(), &logs)

	provided := doRequest(handler, http.MethodGet, "/v1/info", map[string]string{"X-Request-ID": "provided-id"})
	if got := provided.Header().Get("X-Request-ID"); got != "provided-id" {
		t.Fatalf("входящий X-Request-ID не сохранён: %q", got)
	}

	generated := doRequest(handler, http.MethodGet, "/v1/info", nil).Header().Get("X-Request-ID")
	if generated == "" {
		t.Fatal("X-Request-ID не сгенерирован")
	}
	if generated == provided.Header().Get("X-Request-ID") {
		t.Fatalf("сгенерированный идентификатор совпал с входящим: %q", generated)
	}
	second := doRequest(handler, http.MethodGet, "/v1/info", nil).Header().Get("X-Request-ID")
	if second == generated {
		t.Fatalf("идентификаторы повторяются: %q", generated)
	}

	tooLong := strings.Repeat("x", maxRequestIDLength+1)
	replaced := doRequest(handler, http.MethodGet, "/v1/info", map[string]string{"X-Request-ID": tooLong}).Header().Get("X-Request-ID")
	if replaced == tooLong {
		t.Fatal("слишком длинный X-Request-ID принят без замены")
	}

	for _, unsafe := range []string{"bad\nid", "bad\x00id", "bad id", "bad\"id", "bad;id", strings.Repeat("я", 4)} {
		response := doRequest(handler, http.MethodGet, "/v1/info", map[string]string{"X-Request-ID": unsafe})
		got := response.Header().Get("X-Request-ID")
		if got == unsafe || got == "" {
			t.Fatalf("небезопасный X-Request-ID %q не заменён: %q", unsafe, got)
		}
		if strings.ContainsFunc(got, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			t.Fatalf("в ответ попал управляющий символ: %q", got)
		}
		record := lastLogRecord(t, logs.String())
		if id, _ := record["request_id"].(string); id != got {
			t.Fatalf("request_id в журнале = %q, в ответе %q", id, got)
		}
	}
}

// TestStatusRecorderUnwrapsForResponseController проверяет, что обёртка не
// скрывает возможности исходного ResponseWriter: net/http ищет их через Unwrap.
func TestStatusRecorderUnwrapsForResponseController(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	wrapped := &statusRecorder{ResponseWriter: recorder, status: http.StatusOK}

	if err := http.NewResponseController(wrapped).Flush(); err != nil {
		t.Fatalf("ResponseController не добрался до ResponseWriter через обёртку: %v", err)
	}
	if !recorder.Flushed {
		t.Fatal("Flush не дошёл до исходного ResponseWriter")
	}
}

func TestRequestLogRecord(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := newTestHandler(pendingDatabaseChecker(), &logs)

	doRequest(handler, http.MethodGet, "/v1/info", map[string]string{"X-Request-ID": "log-id"})

	records := logRecords(t, logs.String())
	if len(records) != 1 {
		t.Fatalf("ожидалась одна запись журнала, получено %d: %q", len(records), logs.String())
	}
	record := records[0]
	if record["msg"] != "http-запрос" {
		t.Fatalf("msg = %v", record["msg"])
	}
	if record["request_id"] != "log-id" {
		t.Fatalf("request_id = %v", record["request_id"])
	}
	if record["method"] != http.MethodGet {
		t.Fatalf("method = %v", record["method"])
	}
	if record["path"] != "/v1/info" {
		t.Fatalf("path = %v", record["path"])
	}
	if status, ok := record["status"].(float64); !ok || status != http.StatusOK {
		t.Fatalf("status = %v", record["status"])
	}
	if _, ok := record["duration_ms"].(float64); !ok {
		t.Fatalf("duration_ms отсутствует: %v", record)
	}

	// Произвольное содержимое запроса и параметры конфигурации не журналируются.
	for _, secret := range []string{"postgres://", "postgresql://", "password", "CHAT_DATABASE_DSN"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("журнал раскрывает %q: %s", secret, logs.String())
		}
	}
}

// TestHealthzDoesNotEvaluateChecks проверяет, что живость процесса не
// обращается к зависимостям.
func TestHealthzDoesNotEvaluateChecks(t *testing.T) {
	t.Parallel()

	calls := 0
	checker := health.NewChecker(health.Check{Name: "database", Probe: func(context.Context) error {
		calls++
		return nil
	}})

	var logs bytes.Buffer
	recorder := doRequest(newTestHandler(checker, &logs), http.MethodGet, "/healthz", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("/healthz вернул %d, ожидался 200", recorder.Code)
	}
	if calls != 0 {
		t.Fatalf("/healthz вызвал проверки %d раз", calls)
	}
}

func TestReadinessFailureIsLogged(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := newTestHandler(pendingDatabaseChecker(), &logs)

	doRequest(handler, http.MethodGet, "/readyz", nil)

	var found bool
	for _, record := range logRecords(t, logs.String()) {
		if record["msg"] != "проверки готовности не пройдены" {
			continue
		}
		found = true
		if level, _ := record["level"].(string); level != "WARN" {
			t.Fatalf("уровень записи об отказе проверок = %v", record["level"])
		}
		failed, ok := record["failed"].([]any)
		if !ok || len(failed) != 1 {
			t.Fatalf("failed = %v", record["failed"])
		}
		if text, _ := failed[0].(string); !strings.Contains(text, "database") {
			t.Fatalf("запись не называет проверку базы: %v", failed)
		}
	}
	if !found {
		t.Fatalf("отказ проверки не записан в журнал: %q", logs.String())
	}
}

func logRecords(t *testing.T, output string) []map[string]any {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(output), "\n")
	records := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("запись журнала не является JSON: %v (%q)", err, line)
		}
		records = append(records, record)
	}
	return records
}

func lastLogRecord(t *testing.T, output string) map[string]any {
	t.Helper()

	records := logRecords(t, output)
	if len(records) == 0 {
		t.Fatalf("журнал пуст: %q", output)
	}
	return records[len(records)-1]
}

func assertField(t *testing.T, body map[string]any, field, want string) {
	t.Helper()
	if got, _ := body[field].(string); got != want {
		t.Fatalf("%s = %q, ожидалось %q (тело: %v)", field, got, want, body)
	}
}

func assertNotField(t *testing.T, body map[string]any, field string) {
	t.Helper()
	if _, ok := body[field]; ok {
		t.Fatalf("ответ содержит поле %q: %v", field, body)
	}
}

func assertOnlyFields(t *testing.T, body map[string]any, allowed ...string) {
	t.Helper()

	permitted := make(map[string]struct{}, len(allowed))
	for _, field := range allowed {
		permitted[field] = struct{}{}
	}
	for field := range body {
		if _, ok := permitted[field]; !ok {
			t.Fatalf("ответ содержит неописанное поле %q: %v", field, body)
		}
	}
}

func assertErrorBody(t *testing.T, body map[string]any, code string) {
	t.Helper()

	assertField(t, body, "code", code)
	if message, _ := body["message"].(string); message == "" {
		t.Fatalf("в конверте ошибки нет message: %v", body)
	}
	assertOnlyFields(t, body, "code", "message")
}

func assertCheck(t *testing.T, body map[string]any, index int, name, state string) {
	t.Helper()

	checks, isSlice := body["checks"].([]any)
	if !isSlice {
		t.Fatalf("поле checks отсутствует или не является массивом: %v", body)
	}
	if index >= len(checks) {
		t.Fatalf("проверок меньше ожидаемого: %v", checks)
	}
	check, isObject := checks[index].(map[string]any)
	if !isObject {
		t.Fatalf("элемент checks не является объектом: %v", checks[index])
	}
	if got, _ := check["name"].(string); got != name {
		t.Fatalf("проверка %d = %q, ожидалась %q", index, got, name)
	}
	if got, _ := check["state"].(string); got != state {
		t.Fatalf("проверка %q: state = %q, ожидалось %q", name, got, state)
	}
	for field := range check {
		switch field {
		case "name", "state", "detail":
		default:
			t.Fatalf("проверка %q содержит неописанное поле %q: %v", name, field, check)
		}
	}
}
