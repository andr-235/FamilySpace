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
				assertCheck(t, body, 0, "database", true)
				assertCheck(t, body, 1, "storage", true)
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
				assertCheck(t, body, 1, "storage", false)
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
				assertCheck(t, body, 0, "database", true)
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
				assertCheck(t, body, 1, "storage", false)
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

func assertCheck(t *testing.T, body map[string]any, index int, name string, ok bool) {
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
	if got, _ := check["ok"].(bool); got != ok {
		t.Fatalf("проверка %q: ok = %v, ожидалось %v", name, got, ok)
	}
}
