package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

const testInternalSecret = "local-only-internal-secret-0123456789abcdef"

func newInternalHandler(t *testing.T, logs *bytes.Buffer, deps *InternalDeps) http.Handler {
	t.Helper()
	if logs == nil {
		logs = &bytes.Buffer{}
	}
	return NewHandler(Deps{
		Info:     Info{Service: testService, Version: testVersion, Commit: testCommit},
		Checker:  passingChecker(),
		Logger:   slog.New(slog.NewJSONHandler(logs, nil)),
		Internal: deps,
	})
}

func internalRequest(handler http.Handler, method, contentType, secret, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/_internal/v1/sessions/validate", strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if secret != "" {
		request.Header.Set(InternalSecretHeader, secret)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func assertNoStore(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
}

func assertNoInternalSecrets(t *testing.T, label, text string) {
	t.Helper()
	for _, secret := range []string{testInternalSecret, "secret-session-token"} {
		if strings.Contains(text, secret) {
			t.Fatalf("%s содержит секретное значение", label)
		}
	}
}

func TestInternalRouteWithoutDepsIs404(t *testing.T) {
	t.Parallel()

	handler := newInternalHandler(t, nil, nil)
	recorder := internalRequest(handler, http.MethodPost, "application/json", testInternalSecret,
		`{"session_token":"secret-session-token"}`)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("код = %d, ожидался 404", recorder.Code)
	}
	assertNoInternalSecrets(t, "ответ 404", recorder.Body.String())
}

func TestInternalRouteMethodNotAllowed(t *testing.T) {
	t.Parallel()

	handler := newInternalHandler(t, nil, &InternalDeps{Secret: testInternalSecret})
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		recorder := internalRequest(handler, method, "application/json", testInternalSecret, "")
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s: код = %d, ожидался 405", method, recorder.Code)
		}
		if allow := recorder.Header().Get("Allow"); allow != http.MethodPost {
			t.Fatalf("%s: Allow = %q, ожидался POST", method, allow)
		}
		assertNoStore(t, recorder)
	}
}

func TestInternalRouteRejectsMissingOrWrongSecret(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := newInternalHandler(t, &logs, &InternalDeps{Secret: testInternalSecret})

	for _, test := range []struct {
		name   string
		secret string
	}{
		{name: "без секрета"},
		{name: "пустой секрет", secret: " "},
		{name: "неверный секрет", secret: "wrong-internal-secret-0123456789abcdef"},
		{name: "секрет-префикс", secret: testInternalSecret[:len(testInternalSecret)-1]},
	} {
		recorder := internalRequest(handler, http.MethodPost, "application/json", test.secret,
			`{"session_token":"secret-session-token"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s: код = %d, ожидался 401", test.name, recorder.Code)
		}
		body := decodeBody(t, recorder)
		if body["code"] != "invalid_service_secret" {
			t.Fatalf("%s: code = %v, ожидался invalid_service_secret", test.name, body["code"])
		}
		for _, field := range []string{"account_id", "space_id", "role", "expires_at"} {
			if _, ok := body[field]; ok {
				t.Fatalf("%s: ответ раскрывает поле сессии %q", test.name, field)
			}
		}
		assertNoStore(t, recorder)
		assertNoInternalSecrets(t, "ответ 401", recorder.Body.String())
		if strings.Contains(logs.String(), "secret-session-token") ||
			strings.Contains(logs.String(), testInternalSecret) {
			t.Fatal("журнал раскрывает токен или сервисный секрет")
		}
	}
}

func TestInternalRouteValidatesRequestFormat(t *testing.T) {
	t.Parallel()

	handler := newInternalHandler(t, nil, &InternalDeps{Secret: testInternalSecret})

	tests := []struct {
		name        string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
	}{
		{name: "без content-type", body: `{"session_token":"x"}`,
			wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "не JSON", contentType: "text/plain", body: `{"session_token":"x"}`,
			wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "пустое тело", contentType: "application/json", body: "",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "не объект", contentType: "application/json", body: `[]`,
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "неизвестное поле", contentType: "application/json",
			body:       `{"session_token":"x","account_id":"forged"}`,
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "два объекта", contentType: "application/json",
			body:       `{"session_token":"x"}{"session_token":"y"}`,
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "нет токена", contentType: "application/json", body: `{}`,
			wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated"},
		{name: "токен не строка", contentType: "application/json", body: `{"session_token":42}`,
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "слишком длинный токен", contentType: "application/json",
			body:       `{"session_token":"` + strings.Repeat("a", internalMaxTokenLength+1) + `"}`,
			wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated"},
		{name: "слишком большое тело", contentType: "application/json",
			body:       `{"session_token":"` + strings.Repeat("a", internalMaxBodyBytes) + `"}`,
			wantStatus: http.StatusRequestEntityTooLarge, wantCode: "request_too_large"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			recorder := internalRequest(handler, http.MethodPost, test.contentType, testInternalSecret, test.body)
			if recorder.Code != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d (%s)", recorder.Code, test.wantStatus, recorder.Body.String())
			}
			if code, _ := decodeBody(t, recorder)["code"].(string); code != test.wantCode {
				t.Fatalf("code = %q, ожидался %q", code, test.wantCode)
			}
			assertNoStore(t, recorder)
			assertNoInternalSecrets(t, "ответ с ошибкой формата", recorder.Body.String())
		})
	}
}

func TestInternalRouteWithoutSessionServiceIsUnavailable(t *testing.T) {
	t.Parallel()

	handler := newInternalHandler(t, nil, &InternalDeps{Secret: testInternalSecret})
	recorder := internalRequest(handler, http.MethodPost, "application/json", testInternalSecret,
		`{"session_token":"secret-session-token"}`)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("код = %d, ожидался 503", recorder.Code)
	}
	assertNoStore(t, recorder)
}

func TestConstantTimeSecretEqual(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provided string
		expected string
		want     bool
	}{
		{name: "совпадает", provided: testInternalSecret, expected: testInternalSecret, want: true},
		{name: "не совпадает", provided: "a", expected: testInternalSecret},
		{name: "пустой provided", expected: testInternalSecret},
		{name: "пустой expected", provided: testInternalSecret},
		{name: "оба пустые"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := constantTimeSecretEqual(test.provided, test.expected); got != test.want {
				t.Fatalf("constantTimeSecretEqual() = %t, ожидалось %t", got, test.want)
			}
		})
	}
}

func TestSessionExpiresAt(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	lastSeen := now.Add(-time.Hour)

	tests := []struct {
		name     string
		absolute time.Time
		want     time.Time
	}{
		{
			name:     "раньше истекает абсолютный срок",
			absolute: now.Add(48 * time.Hour),
			want:     now.Add(48 * time.Hour),
		},
		{
			name:     "раньше истекает окно бездействия",
			absolute: now.Add(1000 * time.Hour),
			want:     lastSeen.Add(session.IdleTimeout),
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			principal := session.Principal{LastSeenAt: lastSeen, AbsoluteExpiresAt: test.absolute}
			if got := sessionExpiresAt(principal); !got.Equal(test.want) {
				t.Fatalf("sessionExpiresAt() = %s, ожидалось %s", got, test.want)
			}
		})
	}
}
