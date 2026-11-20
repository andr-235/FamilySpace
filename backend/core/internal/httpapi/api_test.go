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

	"github.com/andr-235/familyspace/core/internal/health"
)

const (
	testService = "core-api"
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

func passingChecker() *health.Checker {
	return health.NewChecker(
		health.Check{Name: "database", Probe: func(context.Context) error { return nil }},
		health.Check{Name: "storage", Probe: func(context.Context) error { return nil }},
	)
}

func failingStorageChecker() *health.Checker {
	return health.NewChecker(
		health.Check{Name: "database", Probe: func(context.Context) error { return nil }},
		health.Check{Name: "storage", Probe: func(context.Context) error { return errors.New("бакет недоступен") }},
	)
}

func notIntegratedChecker() *health.Checker {
	return health.NewChecker(health.Pending("database"), health.Pending("storage"))
}

// partiallyIntegratedChecker соответствует этапу 4: проверка базы уже есть,
// проверка хранилища ещё не интегрирована.
func partiallyIntegratedChecker() *health.Checker {
	return health.NewChecker(
		health.Check{Name: "database", Probe: func(context.Context) error { return nil }},
		health.Pending("storage"),
	)
}

func TestRouteMatrix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		path       string
		checker    *health.Checker
		wantStatus int
		verify     func(t *testing.T, body map[string]any)
	}{
		{
			name:       "живость не зависит от проверок",
			method:     http.MethodGet,
			path:       "/healthz",
			checker:    failingStorageChecker(),
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusOK)
			},
		},
		{
			name:       "готовность при доступных зависимостях",
			method:     http.MethodGet,
			path:       "/readyz",
			checker:    passingChecker(),
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusOK)
				assertCheck(t, body, 0, "database", health.CheckOK)
				assertCheck(t, body, 1, "storage", health.CheckOK)
			},
		},
		{
			name:       "проверки не интегрированы",
			method:     http.MethodGet,
			path:       "/readyz",
			checker:    notIntegratedChecker(),
			wantStatus: http.StatusServiceUnavailable,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusDegraded)
				assertCheck(t, body, 0, "database", health.CheckNotIntegrated)
				assertCheck(t, body, 1, "storage", health.CheckNotIntegrated)
			},
		},
		{
			name:       "интегрирована только проверка базы",
			method:     http.MethodGet,
			path:       "/readyz",
			checker:    partiallyIntegratedChecker(),
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusOK)
				assertCheck(t, body, 0, "database", health.CheckOK)
				assertCheck(t, body, 1, "storage", health.CheckNotIntegrated)
			},
		},
		{
			name:       "готовность при отказе хранилища",
			method:     http.MethodGet,
			path:       "/readyz",
			checker:    failingStorageChecker(),
			wantStatus: http.StatusServiceUnavailable,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusDegraded)
				assertCheck(t, body, 1, "storage", health.CheckFailed)
			},
		},
		{
			name:       "информация о сервисе",
			method:     http.MethodGet,
			path:       "/v1/info",
			checker:    passingChecker(),
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "service", testService)
				assertField(t, body, "version", testVersion)
				assertField(t, body, "commit", testCommit)
			},
		},
		{
			name:       "публичный статус",
			method:     http.MethodGet,
			path:       "/v1/status",
			checker:    passingChecker(),
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "service", testService)
				assertField(t, body, "version", testVersion)
				assertField(t, body, "status", health.StatusOK)
				assertCheck(t, body, 0, "database", health.CheckOK)
			},
		},
		{
			name:       "публичный статус при деградации",
			method:     http.MethodGet,
			path:       "/v1/status",
			checker:    failingStorageChecker(),
			wantStatus: http.StatusServiceUnavailable,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "status", health.StatusDegraded)
				assertCheck(t, body, 1, "storage", health.CheckFailed)
			},
		},
		{
			name:       "внешний префикс не обслуживается",
			method:     http.MethodGet,
			path:       "/api/v1/info",
			checker:    passingChecker(),
			wantStatus: http.StatusNotFound,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "code", "not_found")
				assertNotField(t, body, "version")
			},
		},
		{
			name:       "неизвестный маршрут",
			method:     http.MethodGet,
			path:       "/v1/unknown",
			checker:    passingChecker(),
			wantStatus: http.StatusNotFound,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "code", "not_found")
			},
		},
		{
			name:       "метод не поддерживается на публичном маршруте",
			method:     http.MethodPost,
			path:       "/v1/info",
			checker:    passingChecker(),
			wantStatus: http.StatusMethodNotAllowed,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "code", "method_not_allowed")
			},
		},
		{
			name:       "метод не поддерживается на пробе",
			method:     http.MethodPost,
			path:       "/healthz",
			checker:    passingChecker(),
			wantStatus: http.StatusMethodNotAllowed,
			verify: func(t *testing.T, body map[string]any) {
				assertField(t, body, "code", "method_not_allowed")
			},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			recorder := doRequest(newTestHandler(test.checker, &logs), test.method, test.path, nil)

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

func TestReadinessMatrix(t *testing.T) {
	t.Parallel()

	probeFor := func(name, state string) health.Check {
		switch state {
		case health.CheckOK:
			return health.Check{Name: name, Probe: func(context.Context) error { return nil }}
		case health.CheckFailed:
			return health.Check{Name: name, Probe: func(context.Context) error { return errors.New("зависимость недоступна") }}
		case health.CheckNotIntegrated:
			return health.Pending(name)
		default:
			t.Fatalf("неизвестное состояние проверки %q", state)
			return health.Check{}
		}
	}

	tests := []struct {
		name     string
		database string
		storage  string
		wantCode int
	}{
		{
			name:     "обе проверки не интегрированы",
			database: health.CheckNotIntegrated,
			storage:  health.CheckNotIntegrated,
			wantCode: http.StatusServiceUnavailable,
		},
		{
			name:     "база доступна, хранилище не интегрировано",
			database: health.CheckOK,
			storage:  health.CheckNotIntegrated,
			wantCode: http.StatusOK,
		},
		{
			name:     "база недоступна, хранилище не интегрировано",
			database: health.CheckFailed,
			storage:  health.CheckNotIntegrated,
			wantCode: http.StatusServiceUnavailable,
		},
		{
			name:     "обе зависимости доступны",
			database: health.CheckOK,
			storage:  health.CheckOK,
			wantCode: http.StatusOK,
		},
		{
			name:     "хранилище недоступно",
			database: health.CheckOK,
			storage:  health.CheckFailed,
			wantCode: http.StatusServiceUnavailable,
		},
		{
			name:     "база недоступна, хранилище доступно",
			database: health.CheckFailed,
			storage:  health.CheckOK,
			wantCode: http.StatusServiceUnavailable,
		},
		{
			name:     "обе зависимости недоступны",
			database: health.CheckFailed,
			storage:  health.CheckFailed,
			wantCode: http.StatusServiceUnavailable,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			checker := health.NewChecker(
				probeFor("database", test.database),
				probeFor("storage", test.storage),
			)
			handler := newTestHandler(checker, &logs)
			wantStatus := health.StatusOK
			if test.wantCode != http.StatusOK {
				wantStatus = health.StatusDegraded
			}

			ready := doRequest(handler, http.MethodGet, "/readyz", nil)
			if ready.Code != test.wantCode {
				t.Fatalf("/readyz: код = %d, ожидался %d (%s)", ready.Code, test.wantCode, ready.Body.String())
			}
			readyBody := decodeBody(t, ready)
			assertField(t, readyBody, "status", wantStatus)
			assertCheck(t, readyBody, 0, "database", test.database)
			assertCheck(t, readyBody, 1, "storage", test.storage)
			assertOnlyFields(t, readyBody, "status", "checks")

			status := doRequest(handler, http.MethodGet, "/v1/status", nil)
			if status.Code != test.wantCode {
				t.Fatalf("/v1/status: код = %d, ожидался %d (%s)", status.Code, test.wantCode, status.Body.String())
			}
			body := decodeBody(t, status)
			assertField(t, body, "service", testService)
			assertField(t, body, "version", testVersion)
			assertField(t, body, "status", wantStatus)
			assertCheck(t, body, 0, "database", test.database)
			assertCheck(t, body, 1, "storage", test.storage)
			assertOnlyFields(t, body, "service", "version", "status", "checks")

			// Публичный ответ не должен раскрывать параметры подключения.
			text := status.Body.String()
			for _, secret := range []string{"postgres://", "postgresql://", "password", "CORE_DATABASE_DSN"} {
				if strings.Contains(text, secret) {
					t.Fatalf("/v1/status раскрывает %q: %s", secret, text)
				}
			}
		})
	}
}

func TestRequestID(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := newTestHandler(passingChecker(), &logs)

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
	handler := newTestHandler(passingChecker(), &logs)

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
}

// TestHealthzDoesNotEvaluateChecks проверяет, что живость процесса не
// обращается к зависимостям.
func TestHealthzDoesNotEvaluateChecks(t *testing.T) {
	t.Parallel()

	calls := 0
	checker := health.NewChecker(
		health.Check{Name: "database", Probe: func(context.Context) error {
			calls++
			return nil
		}},
		health.Check{Name: "storage", Probe: func(context.Context) error {
			calls++
			return nil
		}},
	)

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
	handler := newTestHandler(failingStorageChecker(), &logs)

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
		if text, _ := failed[0].(string); !strings.Contains(text, "storage") {
			t.Fatalf("запись не называет проверку хранилища: %v", failed)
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
