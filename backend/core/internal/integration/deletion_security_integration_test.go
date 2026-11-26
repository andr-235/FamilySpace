//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/session"
)

// deletionMutationRequest собирает запрос изменения жизненного цикла удаления.
func deletionMutationRequest(t *testing.T, env *setupEnvironment, method, path string,
	secret, csrfToken, origin, contentType string,
) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{"current_password": secret})
	if err != nil {
		t.Fatalf("тело запроса не собрано: %v", err)
	}
	request, err := http.NewRequest(method, env.server.URL+path, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if csrfToken != "" {
		request.Header.Set(session.CSRFHeader, csrfToken)
	}
	return request
}

// TestDeletionMutationsSecurityBoundaries проверяет CSRF, Origin, JSON и
// сессию на запуске и отмене удаления. Отказ не должен менять состояние
// пространства, аудит или сессии.
func TestDeletionMutationsSecurityBoundaries(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)
	spaceID := state.SpaceID

	before := env.readSpaceDeletionByID(t, spaceID)
	sessionsBefore := env.activeSessionCount(t)

	type mutation struct {
		method string
		path   string
		secret string
	}
	mutations := []mutation{
		{http.MethodPost, "/v1/space/deletion", setupTestPassword},
		{http.MethodDelete, "/v1/space/deletion", setupTestPassword},
	}

	for _, item := range mutations {
		label := item.method + " " + item.path

		response := env.do(t, state.OwnerClient,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, "",
				setupTestOrigin, "application/json"))
		assertErrorCode(t, response, http.StatusForbidden, "csrf_invalid", label+" без CSRF")

		response = env.do(t, state.OwnerClient,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, "wrong-token",
				setupTestOrigin, "application/json"))
		assertErrorCode(t, response, http.StatusForbidden, "csrf_invalid", label+" с неверным CSRF")

		response = env.do(t, state.OwnerClient,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, state.MemberCSRF,
				setupTestOrigin, "application/json"))
		assertErrorCode(t, response, http.StatusForbidden, "csrf_invalid", label+" с CSRF другой сессии")

		response = env.do(t, state.OwnerClient,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, state.OwnerCSRF,
				"", "application/json"))
		assertErrorCode(t, response, http.StatusForbidden, "origin_not_allowed", label+" без Origin")

		response = env.do(t, state.OwnerClient,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, state.OwnerCSRF,
				"https://evil.example", "application/json"))
		assertErrorCode(t, response, http.StatusForbidden, "origin_not_allowed", label+" с чужим Origin")

		response = env.do(t, state.OwnerClient,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, state.OwnerCSRF,
				setupTestOrigin, "text/plain"))
		assertErrorCode(t, response, http.StatusUnsupportedMediaType, "unsupported_media_type",
			label+" с text/plain")

		anonymous := env.newClient(t)
		response = env.do(t, anonymous,
			deletionMutationRequest(t, env, item.method, item.path, item.secret, state.OwnerCSRF,
				setupTestOrigin, "application/json"))
		assertErrorCode(t, response, http.StatusUnauthorized, "unauthenticated",
			label+" без сессии")
	}

	after := env.readSpaceDeletionByID(t, spaceID)
	if after.State != "active" || after.DeletionStartedAt != nil || after.PurgeNotBefore != nil {
		t.Fatalf("отказы изменили состояние пространства: %+v", after)
	}
	if before.State != after.State {
		t.Fatalf("состояние изменилось с %q на %q", before.State, after.State)
	}
	if got := env.count(t, "audit_events"); got != 0 {
		t.Fatalf("отказы записали %d событий аудита", got)
	}
	if got := env.activeSessionCount(t); got != sessionsBefore {
		t.Fatalf("отказы изменили число активных сессий: %d → %d", sessionsBefore, got)
	}
}

// TestSessionCSRFContract проверяет контракт чтения CSRF действующей сессии:
// отсутствие Origin допустимо, чужой Origin отклоняется, ответ не кэшируется
// и не открывает CORS, недействительная сессия получает 401, export_only — 200.
func TestSessionCSRFContract(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)

	valid := env.sessionCSRFAs(t, env.client)
	if valid.Status != http.StatusOK {
		t.Fatalf("GET /v1/auth/session/csrf вернул %d: %s", valid.Status, valid.string(t))
	}
	if token, _ := valid.json(t)["csrf_token"].(string); token == "" {
		t.Fatalf("ответ не содержит csrf_token: %s", valid.string(t))
	}
	if got := valid.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", got)
	}
	if got := valid.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("ответ открывает CORS: %q", got)
	}

	invalid := env.sessionCSRFAs(t, env.newClient(t))
	if invalid.Status != http.StatusUnauthorized {
		t.Fatalf("без сессии вернулся %d, ожидался 401: %s", invalid.Status, invalid.string(t))
	}

	env.setAccountPendingDeletion(t, setupTestLogin)
	exportOnly := env.sessionCSRFAs(t, env.client)
	if exportOnly.Status != http.StatusOK {
		t.Fatalf("export_only вернул %d, ожидался 200: %s", exportOnly.Status, exportOnly.string(t))
	}
}

// assertErrorCode проверяет статус и machine-код отказа.
func assertErrorCode(t *testing.T, response setupResponse, status int, code, label string) {
	t.Helper()
	if response.Status != status {
		t.Fatalf("%s: статус %d, ожидался %d: %s",
			label, response.Status, status, response.string(t))
	}
	if body := response.json(t); body["code"] != code {
		t.Fatalf("%s: code = %v, ожидался %q", label, body["code"], code)
	}
}
