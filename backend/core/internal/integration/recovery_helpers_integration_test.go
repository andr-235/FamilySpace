//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/session"
)

// setupCodes читает одноразовый набор резервных кодов из ответа настройки.
func setupCodes(t *testing.T, response setupResponse) []string {
	t.Helper()
	raw, ok := response.json(t)["recovery_codes"].([]any)
	if !ok {
		t.Fatalf("ответ настройки не содержит recovery_codes: %s", response.string(t))
	}
	codes := make([]string, 0, len(raw))
	for _, item := range raw {
		code, ok := item.(string)
		if !ok || code == "" {
			t.Fatalf("recovery_codes содержит нестроковое значение: %v", item)
		}
		codes = append(codes, code)
	}
	return codes
}

func (e *setupEnvironment) verifyRecovery(t *testing.T, client *http.Client, csrfToken, code string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"csrf_token": csrfToken, "code": code})
	if err != nil {
		t.Fatalf("тело проверки кода не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/auth/recovery/verify", string(body), "")
}

func (e *setupEnvironment) recoveryPassword(t *testing.T, client *http.Client, csrfToken, next string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"csrf_token": csrfToken, "new_password": next})
	if err != nil {
		t.Fatalf("тело восстановления не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/auth/recovery/password", string(body), "")
}

func (e *setupEnvironment) recoveryPasswordWithCookies(t *testing.T, cookies map[string]string,
	csrfToken, next string,
) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"csrf_token": csrfToken, "new_password": next})
	if err != nil {
		t.Fatalf("тело восстановления не собрано: %v", err)
	}
	return e.postWithCookies(t, cookies, "/v1/auth/recovery/password", string(body), "")
}

func (e *setupEnvironment) reissueCodes(t *testing.T, client *http.Client, csrfToken, current string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"current_password": current})
	if err != nil {
		t.Fatalf("тело перевыпуска не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/auth/recovery-codes/reissue", string(body), csrfToken)
}

// cookieValue читает cookie из jar клиента.
func (e *setupEnvironment) cookieValue(t *testing.T, client *http.Client, name string) string {
	t.Helper()
	parsed, err := url.Parse(e.server.URL)
	if err != nil {
		t.Fatalf("адрес тестового сервера не разобран: %v", err)
	}
	for _, cookie := range client.Jar.Cookies(parsed) {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

// postWithCookies отправляет POST с явными cookie: так проверяются
// конкурентные запросы и отсутствие сессии при наличии только grant.
func (e *setupEnvironment) postWithCookies(t *testing.T, cookies map[string]string,
	path, body, csrfHeader string,
) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, e.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	if csrfHeader != "" {
		request.Header.Set(session.CSRFHeader, csrfHeader)
	}
	for name, value := range cookies {
		request.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	return e.do(t, &http.Client{Timeout: 30 * time.Second}, request)
}

func (e *setupEnvironment) getWithCookies(t *testing.T, cookies map[string]string, path string) setupResponse {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, e.server.URL+path, nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	for name, value := range cookies {
		request.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	return e.do(t, &http.Client{Timeout: 30 * time.Second}, request)
}

func recoveryCookie(t *testing.T, response setupResponse) string {
	t.Helper()
	return responseCookie(t, response, httpapi.RecoveryCookieName)
}

func recoveryCookiePresent(response setupResponse) bool {
	for _, cookie := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(cookie, httpapi.RecoveryCookieName+"=") {
			return true
		}
	}
	return false
}
