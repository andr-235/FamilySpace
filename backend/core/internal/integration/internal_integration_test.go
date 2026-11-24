//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/session"
)

// validateInternal вызывает внутренний маршрут проверки сессии. Клиент без
// cookie jar: внутренний запрос не должен зависеть от браузерных cookie.
func (e *setupEnvironment) validateInternal(t *testing.T, secret, token string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"session_token": token})
	if err != nil {
		t.Fatalf("тело внутреннего запроса не собрано: %v", err)
	}
	request, err := http.NewRequest(http.MethodPost,
		e.server.URL+"/_internal/v1/sessions/validate", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("внутренний запрос не создан: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if secret != "" {
		request.Header.Set(httpapi.InternalSecretHeader, secret)
	}
	return e.do(t, &http.Client{Timeout: 30 * time.Second}, request)
}

// sessionTokenFromClient читает сырой токен сессии из cookie jar клиента.
func sessionTokenFromClient(t *testing.T, client *http.Client, serverURL string) string {
	t.Helper()
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("адрес тестового сервера не разобран: %v", err)
	}
	for _, cookie := range client.Jar.Cookies(parsed) {
		if cookie.Name == session.CookieName {
			return cookie.Value
		}
	}
	t.Fatal("cookie jar клиента не содержит сессию")
	return ""
}

func assertInternalCacheControl(t *testing.T, response setupResponse) {
	t.Helper()
	if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
}

func assertInternalResponseShape(t *testing.T, response setupResponse) map[string]any {
	t.Helper()
	body := response.json(t)
	if len(body) != 4 {
		t.Fatalf("ответ содержит %d полей, ожидались только account_id, space_id, role, expires_at: %v",
			len(body), body)
	}
	for _, field := range []string{"account_id", "space_id", "role", "expires_at"} {
		if _, ok := body[field]; !ok {
			t.Fatalf("ответ не содержит поле %q: %v", field, body)
		}
	}
	return body
}

// TestInternalSessionValidationReturnsMinimalOwnerAndMember проверяет 200 для
// владельца и участника, allowlist полей и актуальную роль.
func TestInternalSessionValidationReturnsMinimalOwnerAndMember(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	ownerToken := sessionTokenFromClient(t, state.OwnerClient, env.server.URL)
	memberToken := sessionTokenFromClient(t, state.MemberClient, env.server.URL)

	owner := env.validateInternal(t, setupInternalSecret, ownerToken)
	if owner.Status != http.StatusOK {
		t.Fatalf("проверка сессии владельца вернула %d: %s", owner.Status, owner.string(t))
	}
	assertInternalCacheControl(t, owner)
	ownerBody := assertInternalResponseShape(t, owner)
	if ownerBody["account_id"] != state.OwnerAccount || ownerBody["space_id"] != state.SpaceID {
		t.Fatalf("идентификаторы владельца не совпадают: %v", ownerBody)
	}
	if ownerBody["role"] != "owner" {
		t.Fatalf("роль владельца = %v, ожидалась owner", ownerBody["role"])
	}
	expiresAt := readTime(t, ownerBody, "expires_at")
	now := env.clock.Now()
	if !expiresAt.After(now) || expiresAt.After(now.Add(session.AbsoluteTimeout)) {
		t.Fatalf("expires_at = %s вне допустимого окна от %s", expiresAt, now)
	}
	if delta := expiresAt.Sub(now); delta < session.IdleTimeout-time.Minute || delta > session.IdleTimeout+time.Minute {
		t.Fatalf("expires_at = %s, ожидался срок бездействия около %s", expiresAt, session.IdleTimeout)
	}
	assertNoSensitiveValues(t, "ответ внутренней проверки владельца", owner.string(t),
		ownerToken, setupTestPassword, setupInternalSecret)

	member := env.validateInternal(t, setupInternalSecret, memberToken)
	if member.Status != http.StatusOK {
		t.Fatalf("проверка сессии участника вернула %d: %s", member.Status, member.string(t))
	}
	assertInternalCacheControl(t, member)
	memberBody := assertInternalResponseShape(t, member)
	if memberBody["account_id"] != state.MemberAccount || memberBody["space_id"] != state.SpaceID {
		t.Fatalf("идентификаторы участника не совпадают: %v", memberBody)
	}
	if memberBody["role"] != "member" {
		t.Fatalf("роль участника = %v, ожидалась member", memberBody["role"])
	}

	// Повторная проверка не создаёт новую сессию.
	if count := env.sessionCount(t); count != 2 {
		t.Fatalf("после двух проверок сессий %d, ожидалось 2", count)
	}
	assertNoSensitiveValues(t, "журнал внутренней проверки", env.logs.String(),
		ownerToken, memberToken, setupInternalSecret, setupTestPassword)
}

// TestInternalSessionValidationRejectsInvalidSessions проверяет отсутствующую,
// неизвестную, отозванную выходом, сменой пароля и исключением, просроченную
// по бездействию и абсолютному сроку сессию.
func TestInternalSessionValidationRejectsInvalidSessions(t *testing.T) {
	t.Run("неизвестный токен", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)

		for _, test := range []struct {
			name  string
			token string
		}{
			{name: "пустой"},
			{name: "неизвестный", token: "unknown-session-token"},
			{name: "похожий на токен", token: strings.Repeat("a", 43)},
		} {
			response := env.validateInternal(t, setupInternalSecret, test.token)
			if response.Status != http.StatusUnauthorized {
				t.Fatalf("%s: код = %d, ожидался 401: %s", test.name, response.Status, response.string(t))
			}
			if code := response.json(t)["code"]; code != "unauthenticated" {
				t.Fatalf("%s: code = %v, ожидался unauthenticated", test.name, code)
			}
			assertInternalCacheControl(t, response)
		}
	})

	t.Run("выход", func(t *testing.T) {
		env := newSetupEnvironment(t)
		csrf := env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		if response := env.logoutAs(t, env.client, csrf); response.Status != http.StatusOK {
			t.Fatalf("выход вернул %d: %s", response.Status, response.string(t))
		}
		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("отозванная выходом сессия вернула %d: %s", response.Status, response.string(t))
		}
	})

	t.Run("отозванная export_only-сессия", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		env.endMembershipByLogin(t, setupTestLogin)

		// Вход без активного членства выдаёт export_only: сессия действительна,
		// но доступа к пространству не даёт.
		_, csrf := env.loginOK(t, env.client)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		valid := env.validateInternal(t, setupInternalSecret, token)
		if valid.Status != http.StatusForbidden {
			t.Fatalf("действительная export_only-сессия вернула %d, ожидался 403: %s", valid.Status, valid.string(t))
		}
		if response := env.logoutAs(t, env.client, csrf); response.Status != http.StatusOK {
			t.Fatalf("выход export_only вернул %d: %s", response.Status, response.string(t))
		}
		revoked := env.validateInternal(t, setupInternalSecret, token)
		if revoked.Status != http.StatusUnauthorized {
			t.Fatalf("отозванная export_only-сессия вернула %d, ожидался 401, а не 403: %s",
				revoked.Status, revoked.string(t))
		}
	})

	t.Run("смена пароля", func(t *testing.T) {
		env := newSetupEnvironment(t)
		csrf := env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		response := env.changePasswordAs(t, env.client, csrf, setupTestPassword, "new password for internal validation")
		if response.Status != http.StatusOK {
			t.Fatalf("смена пароля вернула %d: %s", response.Status, response.string(t))
		}
		validation := env.validateInternal(t, setupInternalSecret, token)
		if validation.Status != http.StatusUnauthorized {
			t.Fatalf("сессия после смены пароля вернула %d: %s", validation.Status, validation.string(t))
		}
	})

	t.Run("исключение участника", func(t *testing.T) {
		env := newSetupEnvironment(t)
		state := env.setupTwoMembers(t)
		memberToken := sessionTokenFromClient(t, state.MemberClient, env.server.URL)

		response := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
		if response.Status != http.StatusOK {
			t.Fatalf("исключение вернуло %d: %s", response.Status, response.string(t))
		}
		validation := env.validateInternal(t, setupInternalSecret, memberToken)
		if validation.Status != http.StatusUnauthorized {
			t.Fatalf("сессия исключённого вернула %d: %s", validation.Status, validation.string(t))
		}
	})

	t.Run("просрочка по бездействию", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		env.clock.Advance(session.IdleTimeout + time.Second)
		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("сессия без активности вернула %d: %s", response.Status, response.string(t))
		}
	})

	t.Run("абсолютный срок", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		env.clock.Advance(session.AbsoluteTimeout + time.Second)
		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("сессия за абсолютным сроком вернула %d: %s", response.Status, response.string(t))
		}
	})
}

// TestInternalSessionValidationRejectsExportOnly проверяет состояния аккаунта и
// пространства по принятой модели: полный доступ сохраняется в
// pending_deletion, а export_only и очищенное пространство получают 403.
func TestInternalSessionValidationRejectsExportOnly(t *testing.T) {
	t.Run("аккаунт pending_deletion", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)
		env.setAccountPendingDeletion(t, setupTestLogin)

		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusForbidden {
			t.Fatalf("export_only аккаунта вернул %d, ожидался 403: %s", response.Status, response.string(t))
		}
	})

	t.Run("пространство pending_deletion", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		if _, err := env.schema.conn.Exec(testContext(t),
			`UPDATE spaces SET state = 'pending_deletion' WHERE state = 'active'`); err != nil {
			t.Fatalf("не удалось перевести пространство в pending_deletion: %v", err)
		}
		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusOK {
			t.Fatalf("pending_deletion пространства вернул %d, ожидался 200: %s", response.Status, response.string(t))
		}
	})

	t.Run("пространство purging", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		// Схема требует purge_started_at для состояния purging.
		if _, err := env.schema.conn.Exec(testContext(t),
			`UPDATE spaces SET state = 'purging', purge_started_at = now() WHERE state = 'active'`); err != nil {
			t.Fatalf("не удалось перевести пространство в purging: %v", err)
		}
		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusForbidden {
			t.Fatalf("purging пространства вернул %d, ожидался 403: %s", response.Status, response.string(t))
		}
	})

	t.Run("нет активного членства", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)
		env.endMembershipByLogin(t, setupTestLogin)

		response := env.validateInternal(t, setupInternalSecret, token)
		if response.Status != http.StatusForbidden {
			t.Fatalf("сессия без членства вернула %d, ожидался 403: %s", response.Status, response.string(t))
		}
	})
}

// TestInternalSessionValidationExpiryTracksActivity проверяет, что expires_at в
// ответе отражает актуальное last_seen_at: после обновления активности по
// TouchInterval срок бездействия отсчитывается от нового значения.
func TestInternalSessionValidationExpiryTracksActivity(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	token := sessionTokenFromClient(t, env.client, env.server.URL)

	inactiveSince := env.clock.Now().Add(-(session.TouchInterval + time.Minute))
	// created_at сдвигается вместе с last_seen_at: схема требует
	// last_seen_at >= created_at, а проверяется именно обновление активности.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE sessions
		SET created_at = $1::timestamptz - interval '1 minute',
		    last_seen_at = $1::timestamptz
		WHERE account_id = (SELECT id FROM accounts WHERE login = $2)`,
		inactiveSince, setupTestLogin); err != nil {
		t.Fatalf("не удалось отодвинуть last_seen_at: %v", err)
	}

	response := env.validateInternal(t, setupInternalSecret, token)
	if response.Status != http.StatusOK {
		t.Fatalf("проверка сессии вернула %d: %s", response.Status, response.string(t))
	}
	expiresAt := readTime(t, response.json(t), "expires_at")
	want := env.clock.Now().Add(session.IdleTimeout)
	if delta := expiresAt.Sub(want); delta < -time.Minute || delta > time.Minute {
		t.Fatalf("expires_at = %s, ожидался срок бездействия от обновлённого last_seen_at: %s", expiresAt, want)
	}

	var stored time.Time
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT last_seen_at FROM sessions
		WHERE account_id = (SELECT id FROM accounts WHERE login = $1)`,
		setupTestLogin).Scan(&stored); err != nil {
		t.Fatalf("last_seen_at не прочитан: %v", err)
	}
	if delta := stored.Sub(env.clock.Now()); delta < -time.Minute || delta > time.Minute {
		t.Fatalf("last_seen_at = %s, ожидалось обновление до %s", stored, env.clock.Now())
	}
}

// TestInternalSessionValidationRoleFollowsOwnership проверяет, что роль берётся
// из актуального указателя владельца после реальной передачи владения.
func TestInternalSessionValidationRoleFollowsOwnership(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация передачи вернула %d: %s", initiated.Status, initiated.string(t))
	}
	confirmed := env.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if confirmed.Status != http.StatusOK {
		t.Fatalf("подтверждение передачи вернуло %d: %s", confirmed.Status, confirmed.string(t))
	}

	// Подтверждение отзывает сессии обоих, поэтому проверяются новые входы.
	if response := env.login(t, state.OwnerClient, setupTestLogin, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("повторный вход прежнего владельца вернул %d: %s", response.Status, response.string(t))
	}
	if response := env.login(t, state.MemberClient, participantLogin, participantPassword); response.Status != http.StatusOK {
		t.Fatalf("повторный вход нового владельца вернул %d: %s", response.Status, response.string(t))
	}

	oldOwnerToken := sessionTokenFromClient(t, state.OwnerClient, env.server.URL)
	newOwnerToken := sessionTokenFromClient(t, state.MemberClient, env.server.URL)

	oldOwner := env.validateInternal(t, setupInternalSecret, oldOwnerToken)
	if oldOwner.Status != http.StatusOK {
		t.Fatalf("проверка прежнего владельца вернула %d: %s", oldOwner.Status, oldOwner.string(t))
	}
	if role := oldOwner.json(t)["role"]; role != "member" {
		t.Fatalf("роль прежнего владельца = %v, ожидалась member", role)
	}

	newOwner := env.validateInternal(t, setupInternalSecret, newOwnerToken)
	if newOwner.Status != http.StatusOK {
		t.Fatalf("проверка нового владельца вернула %d: %s", newOwner.Status, newOwner.string(t))
	}
	if role := newOwner.json(t)["role"]; role != "owner" {
		t.Fatalf("роль нового владельца = %v, ожидалась owner", role)
	}
}

// TestInternalSessionValidationSecretAndDatabaseFailure проверяет отсутствие
// утечки сессии при неверном сервисном секрете и 503 при недоступной базе.
func TestInternalSessionValidationSecretAndDatabaseFailure(t *testing.T) {
	t.Run("сервисный секрет", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		for _, test := range []struct {
			name   string
			secret string
		}{
			{name: "без секрета"},
			{name: "неверный", secret: "wrong-internal-secret-0123456789abcdef"},
		} {
			response := env.validateInternal(t, test.secret, token)
			if response.Status != http.StatusUnauthorized {
				t.Fatalf("%s: код = %d, ожидался 401: %s", test.name, response.Status, response.string(t))
			}
			body := response.json(t)
			if body["code"] != "invalid_service_secret" {
				t.Fatalf("%s: code = %v, ожидался invalid_service_secret", test.name, body["code"])
			}
			for _, field := range []string{"account_id", "space_id", "role", "expires_at"} {
				if _, ok := body[field]; ok {
					t.Fatalf("%s: ответ раскрывает поле сессии %q", test.name, field)
				}
			}
			assertNoSensitiveValues(t, "ответ при неверном секрете", response.string(t),
				token, setupInternalSecret, setupTestPassword)
		}
	})

	t.Run("недоступная база", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		token := sessionTokenFromClient(t, env.client, env.server.URL)

		// Строка подключения теста содержит search_path изолированной схемы:
		// прокси сохраняет её, поэтому запрос идёт по тем же данным.
		relay := newTCPRelay(t, dsnAddress(t, env.schema.dsn))
		relayDSN := dsnWithHostPort(t, env.schema.dsn, relay.address())

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		config, err := pgxpool.ParseConfig(relayDSN)
		if err != nil {
			t.Fatalf("DSN через тестовый прокси не разобран: %s", sanitized(err, relayDSN))
		}
		pool, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatalf("пул через тестовый прокси не создан: %s", sanitized(err, relayDSN))
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatalf("пул через тестовый прокси не подключается: %s", sanitized(err, relayDSN))
		}

		logs := &syncBuffer{}
		handler := httpapi.NewHandler(httpapi.Deps{
			Info:    httpapi.Info{Service: "core-api", Version: "test", Commit: "test"},
			Checker: health.NewChecker(),
			Logger:  slog.New(slog.NewJSONHandler(logs, nil)),
			Internal: &httpapi.InternalDeps{
				Sessions: session.New(pool),
				Secret:   setupInternalSecret,
			},
		})

		before := internalRequestAgainst(t, handler, setupInternalSecret, token)
		if before.Status != http.StatusOK {
			t.Fatalf("проверка через прокси до отказа вернула %d: %s", before.Status, before.string(t))
		}

		relay.pause()
		after := internalRequestAgainst(t, handler, setupInternalSecret, token)
		if after.Status != http.StatusServiceUnavailable {
			t.Fatalf("проверка при недоступной базе вернула %d, ожидался 503: %s", after.Status, after.string(t))
		}
		if cache := after.Header.Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
		}
		assertNoSensitiveValues(t, "ответ 503", after.string(t), token, setupInternalSecret, setupTestPassword)
		assertNoSensitiveValues(t, "журнал 503", logs.String(), token, setupInternalSecret, setupTestPassword)

		relay.resume()
		recovered := internalRequestAgainst(t, handler, setupInternalSecret, token)
		if recovered.Status != http.StatusOK {
			t.Fatalf("проверка после восстановления базы вернула %d: %s", recovered.Status, recovered.string(t))
		}
	})
}

// internalRequestAgainst выполняет внутренний запрос к произвольному обработчику.
func internalRequestAgainst(t *testing.T, handler http.Handler, secret, token string) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"session_token": token})
	if err != nil {
		t.Fatalf("тело внутреннего запроса не собрано: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/_internal/v1/sessions/validate", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(httpapi.InternalSecretHeader, secret)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return setupResponse{Status: recorder.Code, Header: recorder.Header(), Body: recorder.Body.Bytes()}
}

// dsnWithHostPort заменяет хост и порт строки подключения, сохраняя остальные
// параметры.
func dsnWithHostPort(t *testing.T, dsn, address string) string {
	t.Helper()
	parsed := dsnURL(t, dsn)
	parsed.Host = address
	return parsed.String()
}
