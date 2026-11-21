//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

// TestSessionIdleExpiry проверяет границу 7 дней бездействия.
func TestSessionIdleExpiry(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	_, _ = env.loginOK(t, client)

	env.clock.Advance(session.IdleTimeout + time.Second)
	if response := env.meAs(t, client); response.Status != http.StatusUnauthorized {
		t.Fatalf("сессия после 7 дней бездействия вернула %d, ожидался 401: %s",
			response.Status, response.string(t))
	}

	// Внутри срока сессия действительна и обновляет активность.
	client = env.newClient(t)
	_, _ = env.loginOK(t, client)
	env.clock.Advance(session.IdleTimeout - time.Second)
	if response := env.meAs(t, client); response.Status != http.StatusOK {
		t.Fatalf("сессия внутри 7 дней вернула %d: %s", response.Status, response.string(t))
	}

	// Активность обновлена, поэтому следующие 7 дней считаются заново.
	env.clock.Advance(session.IdleTimeout + time.Second)
	if response := env.meAs(t, client); response.Status != http.StatusUnauthorized {
		t.Fatalf("сессия после нового окна бездействия вернула %d, ожидался 401", response.Status)
	}
}

// TestSessionAbsoluteExpiry проверяет абсолютный срок 30 дней при регулярной
// активности: бездействие при этом не наступает.
func TestSessionAbsoluteExpiry(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	_, _ = env.loginOK(t, client)

	for day := 0; day < 4; day++ {
		env.clock.Advance(6 * 24 * time.Hour)
		if response := env.meAs(t, client); response.Status != http.StatusOK {
			t.Fatalf("день %d: сессия вернула %d: %s", (day+1)*6, response.Status, response.string(t))
		}
	}
	env.clock.Advance(6*24*time.Hour - time.Second)
	if response := env.meAs(t, client); response.Status != http.StatusOK {
		t.Fatalf("за секунду до 30 дней сессия вернула %d: %s", response.Status, response.string(t))
	}

	env.clock.Advance(time.Second)
	if response := env.meAs(t, client); response.Status != http.StatusUnauthorized {
		t.Fatalf("ровно через 30 дней сессия вернула %d, ожидался 401: %s",
			response.Status, response.string(t))
	}
}

// TestSessionTouchIntervalByDatabase проверяет обновление активности на
// конкретной сессии через прямой запрос с cookie.
func TestSessionTouchIntervalByDatabase(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	response, _ := env.loginOK(t, env.newClient(t))
	token := sessionCookie(t, response)
	row := env.readSession(t, token)
	created := row.LastSeenAt

	env.clock.Advance(30 * time.Minute)
	reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", "")
	if reply.Status != http.StatusOK {
		t.Fatalf("GET /v1/me через 30 минут вернул %d: %s", reply.Status, reply.string(t))
	}
	if got := env.readSession(t, token).LastSeenAt; !got.Equal(created) {
		t.Fatalf("last_seen_at обновлён раньше часа: %s -> %s", created, got)
	}

	env.clock.Advance(31 * time.Minute)
	if reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", ""); reply.Status != http.StatusOK {
		t.Fatalf("GET /v1/me через 61 минуту вернул %d: %s", reply.Status, reply.string(t))
	}
	touched := env.readSession(t, token).LastSeenAt
	if !touched.After(created) {
		t.Fatalf("last_seen_at не обновлён после часа: %s", touched)
	}

	env.clock.Advance(30 * time.Minute)
	if reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", ""); reply.Status != http.StatusOK {
		t.Fatalf("GET /v1/me через 91 минуту вернул %d: %s", reply.Status, reply.string(t))
	}
	if got := env.readSession(t, token).LastSeenAt; !got.Equal(touched) {
		t.Fatalf("last_seen_at обновлён повторно внутри часа: %s -> %s", touched, got)
	}
}

// TestSessionSurvivesRestart проверяет, что сессия и её отзыв переживают
// перезапуск Core API: состояние находится в PostgreSQL.
func TestSessionSurvivesRestart(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	response, csrfToken := env.loginOK(t, env.newClient(t))
	token := sessionCookie(t, response)

	restarted := newSetupEnvironmentOnClock(t, env.schema, env.clock)
	if reply := restarted.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", ""); reply.Status != http.StatusOK {
		t.Fatalf("сессия после перезапуска вернула %d: %s", reply.Status, reply.string(t))
	}

	logout := restarted.requestWithCookie(t, http.MethodPost, "/v1/auth/logout", token, csrfToken, "")
	if logout.Status != http.StatusOK {
		t.Fatalf("logout после перезапуска вернул %d: %s", logout.Status, logout.string(t))
	}
	row := env.readSession(t, token)
	if !row.Revoked || row.RevokedReason != session.RevokedLogout {
		t.Fatalf("сессия не отозвана после logout: revoked=%t reason=%q", row.Revoked, row.RevokedReason)
	}

	again := newSetupEnvironmentOnClock(t, env.schema, env.clock)
	if reply := again.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", ""); reply.Status != http.StatusUnauthorized {
		t.Fatalf("отозванная сессия после второго перезапуска вернула %d: %s",
			reply.Status, reply.string(t))
	}
}

// TestLogoutClearsCookieAndRejectsOldToken проверяет очистку cookie и отказ
// повторному использованию старого токена.
func TestLogoutClearsCookieAndRejectsOldToken(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	response, csrfToken := env.loginOK(t, env.newClient(t))
	token := sessionCookie(t, response)

	logout := env.requestWithCookie(t, http.MethodPost, "/v1/auth/logout", token, csrfToken, "")
	if logout.Status != http.StatusOK {
		t.Fatalf("logout вернул %d: %s", logout.Status, logout.string(t))
	}
	if cache := logout.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q", cache)
	}
	cleared := false
	for _, cookie := range logout.Header.Values("Set-Cookie") {
		if !strings.Contains(cookie, session.CookieName+"=") {
			continue
		}
		cleared = strings.Contains(cookie, "Max-Age=0")
	}
	if !cleared {
		t.Fatalf("logout не очистил cookie: %v", logout.Header.Values("Set-Cookie"))
	}

	if reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", ""); reply.Status != http.StatusUnauthorized {
		t.Fatalf("старый токен после logout вернул %d, ожидался 401", reply.Status)
	}
	if reply := env.requestWithCookie(t, http.MethodPost, "/v1/auth/logout", token, csrfToken, ""); reply.Status != http.StatusUnauthorized {
		t.Fatalf("повторный logout старым токеном вернул %d, ожидался 401", reply.Status)
	}
}

// TestSessionCleanupRemovesExpired проверяет фоновую очистку истёкших строк.
func TestSessionCleanupRemovesExpired(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	env.loginOK(t, env.newClient(t))

	env.clock.Advance(session.AbsoluteTimeout + session.CleanupRetention + time.Second)
	removed, err := env.sessions.Cleanup(testContext(t))
	if err != nil {
		t.Fatalf("Cleanup() вернул ошибку: %v", err)
	}
	if removed < 2 {
		t.Fatalf("удалено %d сессий, ожидалось не меньше 2", removed)
	}
	if count := env.sessionCount(t); count != 0 {
		t.Fatalf("после очистки осталось %d сессий", count)
	}
}

// TestRevokeAllForSpaceAndAccount проверяет единый механизм отзыва для будущих
// событий разделов 4–8.
func TestRevokeAllForSpaceAndAccount(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	env.insertSecondActiveMember(t, "member")
	spaceID := env.spaceID(t)
	ownerID := env.accountIDByLogin(t, setupTestLogin)
	memberID := env.accountIDByLogin(t, "member")

	if _, err := env.sessions.Issue(testContext(t), ownerID, session.ScopeFull); err != nil {
		t.Fatalf("Issue(owner) вернул ошибку: %v", err)
	}
	if _, err := env.sessions.Issue(testContext(t), memberID, session.ScopeFull); err != nil {
		t.Fatalf("Issue(member) вернул ошибку: %v", err)
	}

	revoked, err := env.sessions.RevokeAllForSpace(testContext(t), spaceID, session.RevokedSpaceDeletion)
	if err != nil {
		t.Fatalf("RevokeAllForSpace() вернул ошибку: %v", err)
	}
	if revoked < 3 {
		t.Fatalf("отозвано %d сессий пространства, ожидалось не меньше 3", revoked)
	}
	if active := env.activeSessionCount(t); active != 0 {
		t.Fatalf("после отзыва пространства осталось %d активных сессий", active)
	}

	if _, err := env.sessions.Issue(testContext(t), ownerID, session.ScopeFull); err != nil {
		t.Fatalf("Issue(owner) вернул ошибку: %v", err)
	}
	revoked, err = env.sessions.RevokeAllForAccount(testContext(t), ownerID, session.RevokedOwnerRecover)
	if err != nil {
		t.Fatalf("RevokeAllForAccount() вернул ошибку: %v", err)
	}
	if revoked != 1 {
		t.Fatalf("отозвано %d сессий аккаунта, ожидалась 1", revoked)
	}
}
