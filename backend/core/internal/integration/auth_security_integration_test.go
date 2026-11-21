//go:build integration

package integration

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/httpapi"
)

// TestLoginCSRFProtection проверяет доавторизационную пару: отсутствие cookie,
// несовпадение, истечение через 15 минут и очистку после успешного входа.
func TestLoginCSRFProtection(t *testing.T) {
	env := newSetupEnvironmentWithIssuerClock(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	holder := env.newClient(t)
	token := env.fetchAuthCSRF(t, holder)

	// Токен без парной cookie не принимается.
	withoutCookie := env.newClient(t)
	if response := env.loginWithCSRF(t, withoutCookie, token, setupTestLogin, setupTestPassword); response.Status != http.StatusForbidden {
		t.Fatalf("вход без cookie CSRF вернул %d, ожидался 403: %s", response.Status, response.string(t))
	}

	// Неверный токен при наличии cookie тоже не принимается.
	withCookie := env.newClient(t)
	env.fetchAuthCSRF(t, withCookie)
	wrong := env.loginWithCSRF(t, withCookie, "wrong-csrf-token", setupTestLogin, setupTestPassword)
	if wrong.Status != http.StatusForbidden {
		t.Fatalf("неверный CSRF вернул %d, ожидался 403: %s", wrong.Status, wrong.string(t))
	}
	if body := wrong.json(t); body["code"] != "csrf_invalid" {
		t.Fatalf("code = %v", body["code"])
	}

	// Пара живёт 15 минут.
	env.clock.Advance(csrf.TTL + time.Second)
	expired := env.loginWithCSRF(t, holder, token, setupTestLogin, setupTestPassword)
	if expired.Status != http.StatusForbidden {
		t.Fatalf("истёкшая CSRF-пара вернула %d, ожидался 403: %s", expired.Status, expired.string(t))
	}

	freshToken := env.fetchAuthCSRF(t, holder)
	success := env.loginWithCSRF(t, holder, freshToken, setupTestLogin, setupTestPassword)
	if success.Status != http.StatusOK {
		t.Fatalf("вход со свежей CSRF-парой вернул %d: %s", success.Status, success.string(t))
	}
	// responseCookie возвращает пустое значение для Max-Age=0: заголовок
	// именно очищает пару, а не выдаёт новую.
	if cookie := responseCookie(t, success, csrf.CookieName); cookie != "" {
		t.Fatalf("успешный вход не очистил доавторизационную cookie: %q", cookie)
	}
}

// TestSessionCSRFIsBoundToSession проверяет, что после входа CSRF берётся из
// сессии: доавторизационный токен не подходит, а заголовок обязателен.
func TestSessionCSRFIsBoundToSession(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	preAuthToken := env.fetchAuthCSRF(t, client)
	response := env.loginWithCSRF(t, client, preAuthToken, setupTestLogin, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("вход вернул %d: %s", response.Status, response.string(t))
	}
	sessionToken, _ := response.json(t)["csrf_token"].(string)
	if sessionToken == "" || sessionToken == preAuthToken {
		t.Fatalf("вход не выдал отдельный CSRF сессии")
	}

	logout := env.logoutAs(t, client, preAuthToken)
	if logout.Status != http.StatusForbidden {
		t.Fatalf("logout с доавторизационным CSRF вернул %d, ожидался 403", logout.Status)
	}
	logout = env.logoutAs(t, client, "")
	if logout.Status != http.StatusForbidden {
		t.Fatalf("logout без CSRF вернул %d, ожидался 403", logout.Status)
	}
	if me := env.meAs(t, client); me.Status != http.StatusOK {
		t.Fatalf("сессия завершена при отказе CSRF: %d", me.Status)
	}

	logout = env.logoutAs(t, client, sessionToken)
	if logout.Status != http.StatusOK {
		t.Fatalf("logout с CSRF сессии вернул %d: %s", logout.Status, logout.string(t))
	}
}

// TestAuthSecurityBoundaries проверяет Host, Origin и Content-Type на маршрутах
// входа, выхода и текущего пользователя.
func TestAuthSecurityBoundaries(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	// Login: обязательные Origin и JSON проверяются до учётных данных.
	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/auth/login",
		strings.NewReader(`{"csrf_token":"x","login":"owner","password":"y"}`))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	noOrigin := env.request(t, request)
	if noOrigin.Status != http.StatusForbidden {
		t.Fatalf("вход без Origin вернул %d, ожидался 403", noOrigin.Status)
	}
	if body := noOrigin.json(t); body["code"] != "origin_not_allowed" {
		t.Fatalf("code = %v", body["code"])
	}

	request, err = http.NewRequest(http.MethodPost, env.server.URL+"/v1/auth/login", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Add("Origin", "http://127.0.0.1:8081")
	request.Header.Set("Content-Type", "application/json")
	if response := env.request(t, request); response.Status != http.StatusForbidden {
		t.Fatalf("два Origin вернули %d, ожидался 403", response.Status)
	}

	request, err = http.NewRequest(http.MethodPost, env.server.URL+"/v1/auth/login", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "text/plain")
	if response := env.request(t, request); response.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain вернул %d, ожидался 415", response.Status)
	}

	// Недопустимый Host не отличается от неизвестного маршрута на любом
	// маршруте раздела.
	for _, test := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/v1/auth/csrf"},
		{method: http.MethodGet, path: "/v1/me"},
		{method: http.MethodPost, path: "/v1/auth/logout"},
	} {
		request, err := http.NewRequest(test.method, env.server.URL+test.path, strings.NewReader(""))
		if err != nil {
			t.Fatalf("запрос не создан: %v", err)
		}
		request.Host = "evil.example:8080"
		request.Header.Set("Origin", setupTestOrigin)
		request.Header.Set("Content-Type", "application/json")
		response := env.request(t, request)
		if response.Status != http.StatusNotFound {
			t.Fatalf("%s %s с чужим Host вернул %d, ожидался 404",
				test.method, test.path, response.Status)
		}
		if body := response.json(t); body["code"] != "not_found" {
			t.Fatalf("%s %s: code = %v", test.method, test.path, body["code"])
		}
	}

	// Proxy-заголовки не делают чужой Host допустимым.
	request, err = http.NewRequest(http.MethodGet, env.server.URL+"/v1/me", nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = "evil.example:8080"
	request.Header.Set("X-Forwarded-For", "127.0.0.1")
	request.Header.Set("Forwarded", "for=127.0.0.1;proto=http")
	request.Header.Set("X-Real-IP", "127.0.0.1")
	if response := env.request(t, request); response.Status != http.StatusNotFound {
		t.Fatalf("чужой Host с proxy-заголовками вернул %d, ожидался 404", response.Status)
	}
}

// TestLoginRateLimit проверяет 10 неудач за 15 минут на нормализованный логин,
// Retry-After, отсутствие постоянной блокировки и сброс после успеха.
func TestLoginRateLimit(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	for attempt := 1; attempt <= httpapi.LoginAttemptLimit; attempt++ {
		login := setupTestLogin
		if attempt%2 == 0 {
			login = "  OWNER  "
		}
		response := env.login(t, client, login, "wrong password value")
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("неудача %d вернула %d, ожидался 401: %s", attempt, response.Status, response.string(t))
		}
	}

	blocked := env.login(t, client, "Owner", setupTestPassword)
	if blocked.Status != http.StatusTooManyRequests {
		t.Fatalf("попытка сверх лимита вернула %d, ожидался 429: %s", blocked.Status, blocked.string(t))
	}
	if body := blocked.json(t); body["code"] != "rate_limited" {
		t.Fatalf("code = %v", body["code"])
	}
	retryAfter, err := strconv.Atoi(blocked.Header.Get("Retry-After"))
	if err != nil || retryAfter < 1 || retryAfter > 900 {
		t.Fatalf("Retry-After = %q, ожидалось значение 1..900", blocked.Header.Get("Retry-After"))
	}

	// Другой логин имеет отдельное окно.
	if other := env.login(t, client, "ghost", setupTestPassword); other.Status != http.StatusUnauthorized {
		t.Fatalf("другой логин получил %d, ожидался 401", other.Status)
	}

	// После окна вход снова разрешён: блокировка не постоянная.
	env.clock.Advance(httpapi.LoginAttemptWindow + time.Second)
	if allowed := env.login(t, client, setupTestLogin, setupTestPassword); allowed.Status != http.StatusOK {
		t.Fatalf("вход после окна вернул %d: %s", allowed.Status, allowed.string(t))
	}

	// Успешный вход очищает прежние неудачи: следующие 10 попыток снова
	// получают 401, а не 429.
	for attempt := 1; attempt <= httpapi.LoginAttemptLimit; attempt++ {
		response := env.login(t, client, setupTestLogin, "wrong password value")
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("после успеха неудача %d вернула %d: %s", attempt, response.Status, response.string(t))
		}
	}
	if limited := env.login(t, client, setupTestLogin, setupTestPassword); limited.Status != http.StatusTooManyRequests {
		t.Fatalf("после новых 10 неудач вход вернул %d, ожидался 429", limited.Status)
	}
}

// TestLoginRateLimitIgnoresProxyHeaders проверяет, что источник определяется
// прямым адресом соединения, а не X-Forwarded-For, Forwarded или X-Real-IP.
func TestLoginRateLimitIgnoresProxyHeaders(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	for attempt := 1; attempt <= httpapi.LoginAttemptLimit; attempt++ {
		response := env.login(t, client, setupTestLogin, "wrong password value")
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("неудача %d вернула %d: %s", attempt, response.Status, response.string(t))
		}
	}

	csrfToken := env.fetchAuthCSRF(t, client)
	body := `{"csrf_token":"` + csrfToken + `","login":"owner","password":"correct horse battery staple"}`
	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/auth/login", strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", "203.0.113.7")
	request.Header.Set("Forwarded", "for=203.0.113.7")
	request.Header.Set("X-Real-IP", "203.0.113.7")
	response := env.do(t, client, request)
	if response.Status != http.StatusTooManyRequests {
		t.Fatalf("вход с поддельным источником вернул %d, ожидался 429: %s",
			response.Status, response.string(t))
	}
}

// TestLoginTimingDoesNotRevealAccount проверяет, что существующий и
// несуществующий логин обрабатываются сопоставимое время: для отсутствующего
// аккаунта выполняется служебное Argon2id-хеширование.
func TestLoginTimingDoesNotRevealAccount(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	measure := func(login, secret string) time.Duration {
		t.Helper()
		samples := make([]time.Duration, 0, 3)
		for i := 0; i < 3; i++ {
			client := env.newClient(t)
			start := time.Now()
			response := env.login(t, client, login, secret)
			samples = append(samples, time.Since(start))
			if response.Status != http.StatusUnauthorized {
				t.Fatalf("вход %q вернул %d, ожидался 401", login, response.Status)
			}
		}
		// Медиана устойчивее одного замера при фоновой нагрузке.
		for i := 1; i < len(samples); i++ {
			for j := i; j > 0 && samples[j] < samples[j-1]; j-- {
				samples[j], samples[j-1] = samples[j-1], samples[j]
			}
		}
		return samples[len(samples)/2]
	}

	existing := measure(setupTestLogin, "wrong password value")
	unknown := measure("ghost", setupTestPassword)

	ratio := float64(unknown) / float64(existing)
	if ratio < 0.5 || ratio > 2 {
		t.Fatalf("время несуществующего логина %s отличается от существующего %s в %.2f раза",
			unknown, existing, ratio)
	}

	// Пароль и токены не попадают в журнал ни при одном исходе.
	logs := env.logs.String()
	for _, secret := range []string{
		setupTestPassword, "wrong password value", "$argon2id$",
	} {
		if strings.Contains(logs, secret) {
			t.Fatalf("журнал содержит секретное значение")
		}
	}
}

// TestAuthRejectsUnknownFields проверяет строгий JSON: неизвестное поле не
// игнорируется, а тело ограничено по размеру.
func TestAuthRejectsUnknownFields(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	body := `{"csrf_token":"` + csrfToken + `","login":"owner","password":"correct horse battery staple","extra":true}`
	if response := env.postAs(t, client, "/v1/auth/login", body, ""); response.Status != http.StatusBadRequest {
		t.Fatalf("неизвестное поле вернуло %d, ожидался 400: %s", response.Status, response.string(t))
	}

	huge := `{"csrf_token":"` + csrfToken + `","login":"owner","password":"` +
		strings.Repeat("a", 20000) + `"}`
	if response := env.postAs(t, client, "/v1/auth/login", huge, ""); response.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("слишком большое тело вернуло %d, ожидался 413: %s",
			response.Status, response.string(t))
	}

	// Отсутствие сессии на защищённых маршрутах — 401, а не 404 и не 500.
	for _, path := range []string{"/v1/me", "/v1/auth/logout", "/v1/auth/password"} {
		method := http.MethodGet
		if path != "/v1/me" {
			method = http.MethodPost
		}
		response := env.requestWithCookie(t, method, path, "", "", "")
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("%s %s без сессии вернул %d, ожидался 401",
				method, path, response.Status)
		}
	}
}
