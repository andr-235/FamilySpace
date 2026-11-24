package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andr-235/familyspace/chat/internal/coresession"
	"github.com/andr-235/familyspace/chat/internal/health"
)

func passingChecker() *health.Checker {
	return integratedChecker(func(context.Context) error { return nil })
}

const (
	testSessionSecret = "local-only-internal-secret-chat-tests-0123456789"
	testSessionToken  = "valid-session-token-0123456789abcdef"

	testSessionAccount = "6f1c2a4e-9b3d-4a5c-8e7f-0123456789ab"
	testSessionSpace   = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
)

// testSessionNow фиксирует время, чтобы проверка срока не зависела от даты
// запуска.
var testSessionNow = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

type coreStub struct {
	server   *httptest.Server
	requests atomic.Int64
}

// newCoreStub поднимает тестовый Core API и возвращает реальный клиент Chat.
func newCoreStub(t *testing.T, status int, body string) (*coreStub, *coresession.Client) {
	t.Helper()
	stub := &coreStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stub.requests.Add(1)
		if r.URL.Path != coresession.ValidatePath {
			t.Errorf("путь = %s", r.URL.Path)
		}
		if r.Header.Get(coresession.SecretHeader) != testSessionSecret {
			t.Errorf("сервисный секрет не передан")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(stub.server.Close)

	client, err := coresession.NewWithOptions(stub.server.URL, testSessionSecret, coresession.Options{
		Now: func() time.Time { return testSessionNow },
	})
	if err != nil {
		t.Fatalf("клиент Core не создан: %v", err)
	}
	return stub, client
}

func newSessionHandler(t *testing.T, logs *bytes.Buffer, client *coresession.Client) http.Handler {
	t.Helper()
	if logs == nil {
		logs = &bytes.Buffer{}
	}
	return NewHandler(Deps{
		Info:    Info{Service: "chat", Version: "test", Commit: "test"},
		Checker: passingChecker(),
		Logger:  slog.New(slog.NewJSONHandler(logs, nil)),
		Session: &SessionDeps{Validator: client},
	})
}

func sessionCheckRequest(handler http.Handler, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/v1/session-check", nil)
	if token != "" {
		request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestSessionCheckIsAbsentWithoutDeps(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(passingChecker(), &bytes.Buffer{})
	recorder := sessionCheckRequest(handler, testSessionToken)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("код = %d, ожидался 404", recorder.Code)
	}
}

func TestSessionCheckRequiresCookie(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	stub, client := newCoreStub(t, http.StatusOK, `{}`)
	handler := newSessionHandler(t, &logs, client)

	recorder := sessionCheckRequest(handler, "")
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("код = %d, ожидался 401", recorder.Code)
	}
	if code := decodeBody(t, recorder)["code"]; code != "unauthenticated" {
		t.Fatalf("code = %v, ожидался unauthenticated", code)
	}
	if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	if stub.requests.Load() != 0 {
		t.Fatalf("Core получил %d запрос(ов) без cookie", stub.requests.Load())
	}
}

func TestSessionCheckSuccess(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	stub, client := newCoreStub(t, http.StatusOK,
		`{"account_id":"`+testSessionAccount+`","space_id":"`+testSessionSpace+`","role":"owner","expires_at":"2026-12-01T10:00:00Z"}`)
	handler := newSessionHandler(t, &logs, client)

	recorder := sessionCheckRequest(handler, testSessionToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("код = %d, ожидался 200: %s", recorder.Code, recorder.Body.String())
	}
	if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}

	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("тело не является JSON: %v", err)
	}
	if len(body) != 2 || body["status"] != "ok" || body["session"] != "validated" {
		t.Fatalf("ответ содержит лишние или неверные поля: %v", body)
	}
	for _, forbidden := range []string{"account_id", "space_id", "role", "token", "secret"} {
		if _, ok := body[forbidden]; ok {
			t.Fatalf("ответ содержит поле %q", forbidden)
		}
	}
	if strings.Contains(recorder.Body.String(), testSessionToken) ||
		strings.Contains(recorder.Body.String(), testSessionSecret) {
		t.Fatal("ответ раскрывает токен или сервисный секрет")
	}
	if stub.requests.Load() != 1 {
		t.Fatalf("Core получил %d запрос(ов), ожидался 1", stub.requests.Load())
	}

	// Второй защищённый запрос снова обращается к Core: кэша нет.
	if recorder := sessionCheckRequest(handler, testSessionToken); recorder.Code != http.StatusOK {
		t.Fatalf("повторный запрос вернул %d", recorder.Code)
	}
	if stub.requests.Load() != 2 {
		t.Fatalf("Core получил %d запрос(ов), ожидалось 2: результат кэшируется", stub.requests.Load())
	}
	assertChatLogsHaveNoSecrets(t, logs.String())
}

func TestSessionCheckMapsFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		want    int
		wantErr string
	}{
		{name: "отозванная сессия", status: http.StatusUnauthorized,
			body: `{"code":"unauthenticated"}`, want: http.StatusUnauthorized, wantErr: "unauthenticated"},
		{name: "export_only", status: http.StatusForbidden,
			body: `{"code":"forbidden"}`, want: http.StatusForbidden, wantErr: "forbidden"},
		{name: "core недоступен", status: http.StatusServiceUnavailable,
			body: `{"code":"unavailable"}`, want: http.StatusServiceUnavailable, wantErr: "unavailable"},
		{name: "неверный сервисный секрет", status: http.StatusUnauthorized,
			body: `{"code":"invalid_service_secret"}`, want: http.StatusServiceUnavailable, wantErr: "unavailable"},
		{name: "некорректный ответ", status: http.StatusOK,
			body: `{"account_id":"acc-1"}`, want: http.StatusServiceUnavailable, wantErr: "unavailable"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			_, client := newCoreStub(t, test.status, test.body)
			handler := newSessionHandler(t, &logs, client)

			recorder := sessionCheckRequest(handler, testSessionToken)
			if recorder.Code != test.want {
				t.Fatalf("код = %d, ожидался %d: %s", recorder.Code, test.want, recorder.Body.String())
			}
			if code := decodeBody(t, recorder)["code"]; code != test.wantErr {
				t.Fatalf("code = %v, ожидался %s", code, test.wantErr)
			}
			if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
				t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
			}
			if strings.Contains(recorder.Body.String(), testSessionToken) ||
				strings.Contains(recorder.Body.String(), testSessionSecret) {
				t.Fatal("ответ раскрывает токен или сервисный секрет")
			}
			assertChatLogsHaveNoSecrets(t, logs.String())
		})
	}
}

func TestSessionCheckWithoutValidatorIsUnavailable(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := NewHandler(Deps{
		Info:    Info{Service: "chat", Version: "test", Commit: "test"},
		Checker: passingChecker(),
		Logger:  slog.New(slog.NewJSONHandler(&logs, nil)),
		Session: &SessionDeps{},
	})
	recorder := sessionCheckRequest(handler, testSessionToken)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("код = %d, ожидался 503", recorder.Code)
	}
}

func TestSessionCheckMethodNotAllowed(t *testing.T) {
	t.Parallel()

	handler := newSessionHandler(t, &bytes.Buffer{}, nil)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		request := httptest.NewRequest(method, "/v1/session-check", strings.NewReader("{}"))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s: код = %d, ожидался 405", method, recorder.Code)
		}
		if allow := recorder.Header().Get("Allow"); allow != http.MethodGet {
			t.Fatalf("%s: Allow = %q, ожидался GET", method, allow)
		}
		if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("%s: Cache-Control = %q, ожидался no-store", method, cache)
		}
	}
}

func assertChatLogsHaveNoSecrets(t *testing.T, logs string) {
	t.Helper()
	for _, secret := range []string{testSessionToken, testSessionSecret} {
		if strings.Contains(logs, secret) {
			t.Fatal("журнал Chat раскрывает токен или сервисный секрет")
		}
	}
}
