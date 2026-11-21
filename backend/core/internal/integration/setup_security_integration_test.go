//go:build integration

package integration

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// requestWithClient выполняет запрос клиентом без cookie jar.
func (e *setupEnvironment) requestWithClient(t *testing.T, client *http.Client, request *http.Request) setupResponse {
	t.Helper()
	defaultHost(request)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("запрос не выполнен: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("тело ответа не прочитано: %v", err)
	}
	return setupResponse{Status: response.StatusCode, Header: response.Header, Body: body}
}

func setupPostRequest(t *testing.T, env *setupEnvironment, body string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/setup", strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	return request
}

// TestSetupRejectsForeignHostAndOrigin проверяет матрицу Host и Origin.
func TestSetupRejectsForeignHostAndOrigin(t *testing.T) {
	env := newSetupEnvironmentLimited(t, newMigratedSchema(t), 100)
	csrfToken := env.fetchCSRF(t)
	body := setupPayload(setupTestLogin, setupTestName, setupTestPassword, csrfToken)

	tests := []struct {
		name       string
		host       string
		origin     string
		omitOrigin bool
		wantStatus int
		wantCode   string
	}{
		{name: "чужой Host", host: "evil.example:8080", origin: setupTestOrigin,
			wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "Host без порта", host: "127.0.0.1", origin: setupTestOrigin,
			wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "другой порт", host: "127.0.0.1:8081", origin: setupTestOrigin,
			wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "IPv6 без публикации", host: "[::1]:8080", origin: setupTestOrigin,
			wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "суффикс после порта", host: "127.0.0.1:8080.attacker", origin: setupTestOrigin,
			wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "Origin отсутствует", host: setupTestHost, omitOrigin: true,
			wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "Origin null", host: setupTestHost, origin: "null",
			wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "чужой Origin", host: setupTestHost, origin: "http://evil.example",
			wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "другая схема", host: setupTestHost, origin: "https://127.0.0.1:8080",
			wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "Origin dev-сервера без разрешения", host: setupTestHost, origin: "http://127.0.0.1:5173",
			wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "Origin с путём", host: setupTestHost, origin: "http://127.0.0.1:8080/app",
			wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			request := setupPostRequest(t, env, body)
			request.Host = test.host
			if !test.omitOrigin {
				request.Header.Set("Origin", test.origin)
			}

			response := env.request(t, request)
			if response.Status != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d: %s", response.Status, test.wantStatus, response.string(t))
			}
			if got := response.json(t)["code"]; got != test.wantCode {
				t.Fatalf("code = %v, ожидался %q", got, test.wantCode)
			}
			if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
				t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
			}
		})
	}

	// Несколько заголовков Origin неоднозначны и отклоняются.
	multiple := setupPostRequest(t, env, body)
	multiple.Header.Add("Origin", setupTestOrigin)
	multiple.Header.Add("Origin", "http://evil.example")
	if response := env.request(t, multiple); response.Status != http.StatusForbidden {
		t.Fatalf("несколько Origin: код = %d, ожидался 403", response.Status)
	}

	// Без cookie csrf пара недействительна, даже если токен в теле верный.
	freshClient := &http.Client{Timeout: 10 * time.Second}
	noCookie := setupPostRequest(t, env, body)
	noCookie.Header.Set("Origin", setupTestOrigin)
	if response := env.requestWithClient(t, freshClient, noCookie); response.Status != http.StatusForbidden {
		t.Fatalf("без cookie csrf: код = %d, ожидался 403: %s", response.Status, response.string(t))
	}

	// Чужой токен при собственной cookie отклоняется.
	wrongToken := setupPostRequest(t, env,
		setupPayload(setupTestLogin, setupTestName, setupTestPassword, "foreign-token"))
	wrongToken.Header.Set("Origin", setupTestOrigin)
	response := env.request(t, wrongToken)
	if response.Status != http.StatusForbidden {
		t.Fatalf("чужой csrf: код = %d, ожидался 403", response.Status)
	}
	if got := response.json(t)["code"]; got != "csrf_invalid" {
		t.Fatalf("чужой csrf: code = %v, ожидался csrf_invalid", got)
	}

	// GET csrf с недопустимым Host не выдаёт пару.
	csrfRequest, err := http.NewRequest(http.MethodGet, env.server.URL+"/v1/setup/csrf", nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	csrfRequest.Host = "evil.example:8080"
	csrfResponse := env.request(t, csrfRequest)
	if csrfResponse.Status != http.StatusNotFound {
		t.Fatalf("csrf с чужим Host: код = %d, ожидался 404", csrfResponse.Status)
	}
	for _, cookie := range csrfResponse.Header.Values("Set-Cookie") {
		if strings.HasPrefix(cookie, "fs_csrf=") {
			t.Fatal("csrf с чужим Host выдал cookie")
		}
	}

	spaces, accounts, memberships, sessions := env.counts(t)
	if spaces != 0 || accounts != 0 || memberships != 0 || sessions != 0 {
		t.Fatalf("отклонённые запросы создали данные: spaces=%d accounts=%d memberships=%d sessions=%d",
			spaces, accounts, memberships, sessions)
	}
}

// TestSetupIgnoresProxyHeaders проверяет, что X-Forwarded-For, Forwarded и
// X-Real-IP не заменяют Host и не обходят лимит попыток.
func TestSetupIgnoresProxyHeaders(t *testing.T) {
	env := newSetupEnvironment(t)
	csrfToken := env.fetchCSRF(t)
	body := setupPayload(setupTestLogin, setupTestName, setupTestPassword, csrfToken)

	// Поддельный loopback-адрес в proxy-заголовках не делает недопустимый Host
	// допустимым.
	foreign := setupPostRequest(t, env, body)
	foreign.Host = "evil.example:8080"
	foreign.Header.Set("Origin", setupTestOrigin)
	foreign.Header.Set("X-Forwarded-For", "127.0.0.1")
	foreign.Header.Set("Forwarded", "for=127.0.0.1;proto=http")
	foreign.Header.Set("X-Real-IP", "127.0.0.1")
	if response := env.request(t, foreign); response.Status != http.StatusNotFound {
		t.Fatalf("чужой Host с proxy-заголовками: код = %d, ожидался 404", response.Status)
	}

	// Разные значения X-Forwarded-For не создают отдельные окна лимита.
	for attempt := 1; attempt <= 5; attempt++ {
		request := setupPostRequest(t, env,
			setupPayload(setupTestLogin, setupTestName, setupTestPassword, "wrong-token"))
		request.Header.Set("Origin", setupTestOrigin)
		request.Header.Set("X-Forwarded-For", "203.0.113."+strconv.Itoa(attempt))
		if response := env.request(t, request); response.Status != http.StatusForbidden {
			t.Fatalf("попытка %d: код = %d, ожидался 403", attempt, response.Status)
		}
	}
	blocked := setupPostRequest(t, env,
		setupPayload(setupTestLogin, setupTestName, setupTestPassword, "wrong-token"))
	blocked.Header.Set("Origin", setupTestOrigin)
	blocked.Header.Set("X-Forwarded-For", "127.0.0.1")
	if response := env.request(t, blocked); response.Status != http.StatusTooManyRequests {
		t.Fatalf("шестая попытка с поддельным X-Forwarded-For: код = %d, ожидался 429",
			response.Status)
	}

	// После окна корректный запрос с поддельными proxy-заголовками проходит:
	// заголовки игнорируются, а не блокируют настройку.
	env.clock.Advance(15*time.Minute + time.Second)
	valid := setupPostRequest(t, env, body)
	valid.Header.Set("Origin", setupTestOrigin)
	valid.Header.Set("X-Forwarded-For", "203.0.113.9")
	valid.Header.Set("Forwarded", "for=203.0.113.9")
	if response := env.request(t, valid); response.Status != http.StatusCreated {
		t.Fatalf("корректная настройка с proxy-заголовками вернула %d: %s",
			response.Status, response.string(t))
	}
}

// TestSetupHostHeaderCannotBeOverriddenByQuery проверяет, что Host берётся из
// HTTP-запроса, а не из параметров.
func TestSetupHostHeaderCannotBeOverriddenByQuery(t *testing.T) {
	env := newSetupEnvironmentLimited(t, newMigratedSchema(t), 100)

	request, err := http.NewRequest(http.MethodGet,
		env.server.URL+"/v1/setup/status?host=127.0.0.1:8080", nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = "evil.example:8080"
	if response := env.request(t, request); response.Status != http.StatusNotFound {
		t.Fatalf("код = %d, ожидался 404", response.Status)
	}
}
