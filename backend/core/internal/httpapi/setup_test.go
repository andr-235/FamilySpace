package httpapi

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSetupAccessHostAllowlist(t *testing.T) {
	t.Parallel()

	access := NewSetupAccess(nil)

	allowed := []string{"127.0.0.1:8080", "localhost:8080", "LOCALHOST:8080"}
	for _, host := range allowed {
		if !access.AllowsHost(host) {
			t.Fatalf("Host %q отклонён, хотя входит в allowlist", host)
		}
	}

	rejected := []string{
		"", "127.0.0.1", "127.0.0.1:8081", "localhost", "localhost:80",
		"127.0.0.1:8080.attacker", "attacker@127.0.0.1:8080", "evil:8080",
		"sub.localhost:8080", "[::1]:8080", "127.0.0.1:5173",
	}
	for _, host := range rejected {
		if access.AllowsHost(host) {
			t.Fatalf("Host %q принят, хотя не входит в allowlist", host)
		}
	}
}

func TestSetupAccessDevOriginIsExplicit(t *testing.T) {
	t.Parallel()

	prod := NewSetupAccess(nil)
	if prod.AllowsHost("127.0.0.1:5173") {
		t.Fatal("production allowlist принял порт dev-сервера")
	}
	if prod.AllowsOrigin("http://127.0.0.1:5173") {
		t.Fatal("production allowlist принял Origin dev-сервера")
	}

	dev := NewSetupAccess([]string{"http://127.0.0.1:5173"})
	if !dev.AllowsHost("127.0.0.1:5173") || !dev.AllowsOrigin("http://127.0.0.1:5173") {
		t.Fatal("явно разрешённый dev-origin не принят")
	}
	if dev.AllowsOrigin("http://localhost:5173") {
		t.Fatal("неразрешённый dev-origin принят")
	}
	if !dev.AllowsHost("127.0.0.1:8080") {
		t.Fatal("production Host потерян при добавлении dev-origin")
	}
}

func TestSetupAccessOriginAllowlist(t *testing.T) {
	t.Parallel()

	access := NewSetupAccess(nil)

	allowed := []string{
		"http://127.0.0.1:8080",
		"http://localhost:8080",
		"http://LOCALHOST:8080",
		"http://127.0.0.1:8080/",
	}
	for _, origin := range allowed {
		if !access.AllowsOrigin(origin) {
			t.Fatalf("Origin %q отклонён, хотя разрешён", origin)
		}
	}

	rejected := []string{
		"", "null", "http://evil.example", "http://127.0.0.1:5173",
		"https://127.0.0.1:8080", "http://127.0.0.1:8080/path",
		"http://127.0.0.1:8080?x=1", "http://user@127.0.0.1:8080",
		"http://127.0.0.1:8080#fragment", "http://127.0.0.1:8080.attacker",
	}
	for _, origin := range rejected {
		if access.AllowsOrigin(origin) {
			t.Fatalf("Origin %q принят, хотя не разрешён", origin)
		}
	}
}

func TestSetupLimiterWindow(t *testing.T) {
	t.Parallel()

	current := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	limiter := NewSetupLimiter(3, 15*time.Minute, func() time.Time { return current })

	for attempt := 1; attempt <= 3; attempt++ {
		if _, allowed := limiter.Allow("127.0.0.1"); !allowed {
			t.Fatalf("попытка %d отклонена внутри лимита", attempt)
		}
	}

	retryAfter, allowed := limiter.Allow("127.0.0.1")
	if allowed {
		t.Fatal("попытка сверх лимита разрешена")
	}
	if retryAfter <= 0 || retryAfter > 15*time.Minute {
		t.Fatalf("Retry-After = %s, ожидалось значение в пределах окна", retryAfter)
	}

	if _, allowed := limiter.Allow("другой-адрес"); !allowed {
		t.Fatal("лимит одного адреса затронул другой")
	}

	current = current.Add(15*time.Minute + time.Second)
	if _, allowed := limiter.Allow("127.0.0.1"); !allowed {
		t.Fatal("попытка не разрешена после окна")
	}
}

func TestSetupLimiterIsNoopWhenDisabled(t *testing.T) {
	t.Parallel()

	var limiter *SetupLimiter
	if _, allowed := limiter.Allow("127.0.0.1"); !allowed {
		t.Fatal("nil-ограничитель отклонил попытку")
	}
}

func TestDecodeSetupRequest(t *testing.T) {
	t.Parallel()

	valid := `{"csrf_token":"token","login":"owner","display_name":"Владелец","password":"valid password"}`

	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "корректный объект", body: valid},
		{name: "пустое тело", body: "", wantStatus: http.StatusBadRequest},
		{name: "не JSON", body: "login=owner", wantStatus: http.StatusBadRequest},
		{name: "массив", body: `[]`, wantStatus: http.StatusBadRequest},
		{name: "неизвестное поле", body: `{"login":"owner","admin":true}`, wantStatus: http.StatusBadRequest},
		{name: "два объекта", body: valid + valid, wantStatus: http.StatusBadRequest},
		{name: "слишком большое тело", body: `{"padding":"` + strings.Repeat("a", setupMaxBodyBytes) + `"}`, wantStatus: http.StatusRequestEntityTooLarge},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(http.MethodPost, "/v1/setup", strings.NewReader(test.body))
			recorder := httptest.NewRecorder()

			decoded, bodyError := decodeSetupRequest(recorder, request)
			if test.wantStatus == 0 {
				if bodyError != nil {
					t.Fatalf("декодирование отклонено: %+v", bodyError)
				}
				if decoded.Login != "owner" || decoded.DisplayName != "Владелец" || decoded.CSRFToken != "token" {
					t.Fatalf("поля прочитаны неверно: %+v", decoded)
				}
				return
			}
			if bodyError == nil {
				t.Fatal("некорректное тело принято")
			}
			if bodyError.status != test.wantStatus {
				t.Fatalf("статус = %d, ожидался %d", bodyError.status, test.wantStatus)
			}
		})
	}
}

func TestSetupRoutesMethodNotAllowed(t *testing.T) {
	t.Parallel()

	handler := NewHandler(Deps{
		Info:    Info{Service: testService},
		Checker: passingChecker(),
		Logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Setup:   &SetupDeps{},
	})

	tests := []struct {
		method string
		path   string
		allow  string
	}{
		{method: http.MethodPost, path: "/v1/setup/status", allow: http.MethodGet},
		{method: http.MethodPost, path: "/v1/setup/csrf", allow: http.MethodGet},
		{method: http.MethodGet, path: "/v1/setup", allow: http.MethodPost},
		{method: http.MethodDelete, path: "/v1/setup", allow: http.MethodPost},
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

func TestSetupRoutesWithoutDepsAre404(t *testing.T) {
	t.Parallel()

	handler := NewHandler(Deps{
		Info:    Info{Service: testService},
		Checker: passingChecker(),
		Logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})

	for _, path := range []string{"/v1/setup/status", "/v1/setup/csrf"} {
		recorder := doRequest(handler, http.MethodGet, path, nil)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s вернул %d, ожидался 404", path, recorder.Code)
		}
	}
}

func TestSetupCookieAttributes(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodGet, "/v1/setup/csrf", nil)
	recorder := httptest.NewRecorder()

	setSetupCookie(recorder, request, "fs_csrf", "value", 900)

	var found *http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "fs_csrf" {
			found = cookie
		}
	}
	if found == nil {
		t.Fatal("cookie не установлена")
	}
	if !found.HttpOnly {
		t.Fatal("cookie не HttpOnly")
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
	if found.Secure {
		t.Fatal("Secure установлен без HTTPS")
	}
}

// TestSetupLimiterIgnoresProxyHeaders проверяет, что ключ ограничителя берётся
// из прямого соединения, а не из заголовков прокси.
func TestSetupLimiterIgnoresProxyHeaders(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/v1/setup", bytes.NewReader(nil))
	request.RemoteAddr = "172.18.0.5:54321"
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	request.Header.Set("Forwarded", "for=203.0.113.9")
	request.Header.Set("X-Real-IP", "203.0.113.9")

	if key := clientKey(request); key != "172.18.0.5" {
		t.Fatalf("ключ ограничителя = %q, ожидался адрес прямого соединения", key)
	}
}
