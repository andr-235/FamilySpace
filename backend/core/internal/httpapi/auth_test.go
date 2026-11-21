package httpapi

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

func TestAuthRoutesMethodNotAllowed(t *testing.T) {
	t.Parallel()

	handler := NewHandler(Deps{
		Info:    Info{Service: testService},
		Checker: passingChecker(),
		Logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Auth:    &AuthDeps{},
	})

	tests := []struct {
		method string
		path   string
		allow  string
	}{
		{method: http.MethodPost, path: "/v1/auth/csrf", allow: http.MethodGet},
		{method: http.MethodGet, path: "/v1/auth/login", allow: http.MethodPost},
		{method: http.MethodGet, path: "/v1/auth/logout", allow: http.MethodPost},
		{method: http.MethodGet, path: "/v1/auth/password", allow: http.MethodPost},
		{method: http.MethodGet, path: "/v1/auth/recovery/verify", allow: http.MethodPost},
		{method: http.MethodGet, path: "/v1/auth/recovery/password", allow: http.MethodPost},
		{method: http.MethodGet, path: "/v1/auth/recovery-codes/reissue", allow: http.MethodPost},
		{method: http.MethodPost, path: "/v1/me", allow: http.MethodGet},
	}

	for _, test := range tests {
		test := test
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			t.Parallel()

			recorder := doRequest(handler, test.method, test.path, nil)
			if recorder.Code != http.StatusMethodNotAllowed {
				t.Fatalf("код = %d, ожидался 405 (%s)", recorder.Code, recorder.Body.String())
			}
			if allow := recorder.Header().Get("Allow"); allow != test.allow {
				t.Fatalf("Allow = %q, ожидался %q", allow, test.allow)
			}
			if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
				t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
			}
		})
	}
}

func TestAuthRoutesWithoutDepsAre404(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	handler := newTestHandler(passingChecker(), &logs)

	for _, test := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/v1/auth/csrf"},
		{method: http.MethodPost, path: "/v1/auth/login"},
		{method: http.MethodPost, path: "/v1/auth/recovery/verify"},
		{method: http.MethodPost, path: "/v1/auth/recovery/password"},
		{method: http.MethodPost, path: "/v1/auth/recovery-codes/reissue"},
		{method: http.MethodGet, path: "/v1/me"},
		// owner-recover существует только как локальная команда.
		{method: http.MethodPost, path: "/v1/owner-recover"},
		{method: http.MethodPost, path: "/v1/auth/owner-recover"},
	} {
		recorder := doRequest(handler, test.method, test.path, nil)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s %s вернул %d, ожидался 404", test.method, test.path, recorder.Code)
		}
	}
}

func TestLoginRateKeyNormalizesLogin(t *testing.T) {
	t.Parallel()

	first := loginRateKey("  Owner.Name  ", "127.0.0.1")
	second := loginRateKey("OWNER.NAME", "127.0.0.1")
	if first != second {
		t.Fatalf("ключ зависит от регистра или пробелов: %q != %q", first, second)
	}
	if first == loginRateKey("owner.name", "127.0.0.2") {
		t.Fatal("ключ не учитывает источник")
	}

	long := loginRateKey(strings.Repeat("x", 10000), "127.0.0.1")
	if len(long) > 100 {
		t.Fatalf("ключ недопустимого логина не ограничен: %d байт", len(long))
	}
}

func TestRetryAfterSecondsRoundsUp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value time.Duration
		want  int
	}{
		{value: 0, want: 1},
		{value: time.Nanosecond, want: 1},
		{value: 900 * time.Millisecond, want: 1},
		{value: time.Second, want: 1},
		{value: time.Second + time.Nanosecond, want: 2},
		{value: 15 * time.Minute, want: 900},
	}
	for _, test := range tests {
		if got := retryAfterSeconds(test.value); got != test.want {
			t.Fatalf("retryAfterSeconds(%s) = %d, ожидалось %d", test.value, got, test.want)
		}
	}
}

func TestRequireSessionCSRF(t *testing.T) {
	t.Parallel()

	token := "session csrf token"
	sum := sha256.Sum256([]byte(token))
	principal := session.Principal{CSRFTokenHash: sum[:]}
	handler := authHandlers{deps: Deps{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}}

	tests := []struct {
		name    string
		headers []string
		want    bool
	}{
		{name: "без заголовка", want: false},
		{name: "неправильный токен", headers: []string{"wrong"}, want: false},
		{name: "правильный токен", headers: []string{token}, want: true},
		{name: "два заголовка", headers: []string{token, token}, want: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(http.MethodPost, "/v1/auth/logout", nil)
			for _, value := range test.headers {
				request.Header.Add(session.CSRFHeader, value)
			}
			recorder := httptest.NewRecorder()
			ok := handler.requireSessionCSRF(recorder, request, principal)
			if ok != test.want {
				t.Fatalf("requireSessionCSRF() = %t, ожидалось %t", ok, test.want)
			}
			if !test.want && recorder.Code != http.StatusForbidden {
				t.Fatalf("код = %d, ожидался 403", recorder.Code)
			}
		})
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	request.TLS = &tls.ConnectionState{}
	recorder := httptest.NewRecorder()

	setSessionCookie(recorder, request, "token")

	var found *http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == session.CookieName {
			found = cookie
		}
	}
	if found == nil {
		t.Fatalf("cookie %s не установлена", session.CookieName)
	}
	if !found.HttpOnly {
		t.Fatal("cookie сессии не HttpOnly")
	}
	if found.SameSite != http.SameSiteLaxMode {
		t.Fatalf("SameSite = %v, ожидался Lax", found.SameSite)
	}
	if found.Path != "/" {
		t.Fatalf("Path = %q, ожидался /", found.Path)
	}
	if found.Domain != "" {
		t.Fatalf("Domain = %q, ожидался пустой", found.Domain)
	}
	if !found.Secure {
		t.Fatal("Secure не установлен при HTTPS")
	}
	if found.MaxAge != int(session.AbsoluteTimeout/time.Second) {
		t.Fatalf("MaxAge = %d, ожидался %d", found.MaxAge, int(session.AbsoluteTimeout/time.Second))
	}
}

func TestSessionCookieSecureBehindGateway(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		tls       bool
		forwarded string
		want      bool
	}{
		{name: "HTTP напрямую", want: false},
		{name: "TLS на сервере", tls: true, want: true},
		{name: "HTTPS за gateway", forwarded: "https", want: true},
		{name: "HTTP за gateway", forwarded: "http", want: false},
		{name: "несколько значений", forwarded: "https, http", want: true},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
			if test.tls {
				request.TLS = &tls.ConnectionState{}
			}
			if test.forwarded != "" {
				request.Header.Set("X-Forwarded-Proto", test.forwarded)
			}
			recorder := httptest.NewRecorder()
			setSessionCookie(recorder, request, "token")

			var found *http.Cookie
			for _, cookie := range recorder.Result().Cookies() {
				if cookie.Name == session.CookieName {
					found = cookie
				}
			}
			if found == nil {
				t.Fatalf("cookie %s не установлена", session.CookieName)
			}
			if found.Secure != test.want {
				t.Fatalf("Secure = %t, ожидалось %t", found.Secure, test.want)
			}
		})
	}
}
