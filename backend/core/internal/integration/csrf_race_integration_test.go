//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/andr-235/familyspace/core/internal/session"
)

// setSessionLegacy переводит сессию в старую схему CSRF и снимает отзыв,
// чтобы следующий прогон начинался с действующей сессии.
func setSessionLegacy(t *testing.T, ctx context.Context, env *setupEnvironment,
	token, csrf string,
) {
	t.Helper()
	if _, err := env.schema.conn.Exec(ctx, `
		UPDATE sessions
		SET csrf_scheme = 'legacy', csrf_token_hash = $2,
		    revoked_at = NULL, revoked_reason = NULL
		WHERE token_hash = $1`, hashBytes(token), hashBytes(csrf)); err != nil {
		t.Fatalf("сессия не переведена в legacy: %v", err)
	}
}

func sessionRevoked(t *testing.T, ctx context.Context, env *setupEnvironment, token string) bool {
	t.Helper()
	var revoked bool
	if err := env.schema.conn.QueryRow(ctx, `
		SELECT revoked_at IS NOT NULL FROM sessions WHERE token_hash = $1`,
		hashBytes(token)).Scan(&revoked); err != nil {
		t.Fatalf("состояние отзыва не прочитано: %v", err)
	}
	return revoked
}

// TestSessionCSRFRecoveryRacesWithLogout проверяет три прогона гонки
// восстановления и выхода: отзыв не отменяется, сессия не возвращается.
func TestSessionCSRFRecoveryRacesWithLogout(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	ctx := testContext(t)
	rawToken := env.rawSessionToken(t, env.client)
	derived := derivedFor(t, rawToken)

	for round := 0; round < 3; round++ {
		oldCSRF := randomLegacyCSRF(t)
		setSessionLegacy(t, ctx, env, rawToken, oldCSRF)
		// Выход очищает cookie клиента, поэтому каждая итерация получает
		// клиент с исходным токеном заново.
		client := clientWithToken(t, env, rawToken)

		var wg sync.WaitGroup
		var csrfResponse setupResponse
		var logoutResponse setupResponse
		wg.Add(2)
		go func() {
			defer wg.Done()
			csrfResponse = env.sessionCSRFAs(t, client)
		}()
		go func() {
			defer wg.Done()
			// Вкладка, которая ещё помнит старый случайный CSRF, выходит
			// одновременно с восстановлением в другой вкладке.
			logoutResponse = env.logoutAs(t, client, oldCSRF)
		}()
		wg.Wait()

		if logoutResponse.Status != http.StatusOK && logoutResponse.Status != http.StatusForbidden {
			t.Fatalf("прогон %d: выход вернул %d: %s",
				round, logoutResponse.Status, logoutResponse.string(t))
		}
		if csrfResponse.Status != http.StatusOK && csrfResponse.Status != http.StatusUnauthorized {
			t.Fatalf("прогон %d: восстановление вернуло %d: %s",
				round, csrfResponse.Status, csrfResponse.string(t))
		}
		// Если переход успел первым, старый CSRF уже недействителен; выход
		// завершается производным токеном. Отзыв в любом случае окончателен.
		if !sessionRevoked(t, ctx, env, rawToken) {
			finished := env.logoutAs(t, client, derived)
			if finished.Status != http.StatusOK {
				t.Fatalf("прогон %d: выход после перехода вернул %d: %s",
					round, finished.Status, finished.string(t))
			}
		}
		if !sessionRevoked(t, ctx, env, rawToken) {
			t.Fatalf("прогон %d: выход не отозвал сессию", round)
		}
		if _, err := env.sessions.Authenticate(ctx, rawToken); !errors.Is(err, session.ErrInvalid) {
			t.Fatalf("прогон %d: сессия после выхода действительна (%v)", round, err)
		}
	}
}

// TestSessionCSRFRecoveryRacesWithPasswordChange проверяет гонку с реальной
// сменой пароля: все сессии аккаунта отозваны, восстановление не возвращает
// доступ.
func TestSessionCSRFRecoveryRacesWithPasswordChange(t *testing.T) {
	for round := 0; round < 3; round++ {
		round := round
		t.Run("прогон", func(t *testing.T) {
			env := newSetupEnvironment(t)
			env.setUpOwner(t)
			ctx := testContext(t)
			rawToken := env.rawSessionToken(t, env.client)
			derived := derivedFor(t, rawToken)
			oldCSRF := randomLegacyCSRF(t)
			setSessionLegacy(t, ctx, env, rawToken, oldCSRF)

			var wg sync.WaitGroup
			var csrfResponse, passwordResponse setupResponse
			wg.Add(2)
			go func() {
				defer wg.Done()
				csrfResponse = env.sessionCSRFAs(t, env.client)
			}()
			go func() {
				defer wg.Done()
				passwordResponse = env.changePasswordAs(t, env.client, oldCSRF,
					setupTestPassword, "НовыйПароль-Этап-11-2026")
			}()
			wg.Wait()

			if passwordResponse.Status != http.StatusOK && passwordResponse.Status != http.StatusForbidden {
				t.Fatalf("прогон %d: смена пароля вернула %d: %s",
					round, passwordResponse.Status, passwordResponse.string(t))
			}
			if csrfResponse.Status != http.StatusOK && csrfResponse.Status != http.StatusUnauthorized {
				t.Fatalf("прогон %d: восстановление вернуло %d: %s",
					round, csrfResponse.Status, csrfResponse.string(t))
			}
			if !sessionRevoked(t, ctx, env, rawToken) {
				// Переход успел первым и инвалидировал старый CSRF; повторяем
				// действие уже с производным токеном.
				finished := env.changePasswordAs(t, env.client, derived,
					setupTestPassword, "НовыйПароль-Этап-11-2026")
				if finished.Status != http.StatusOK {
					t.Fatalf("прогон %d: смена пароля после перехода вернула %d: %s",
						round, finished.Status, finished.string(t))
				}
			}
			if !sessionRevoked(t, ctx, env, rawToken) {
				t.Fatalf("прогон %d: смена пароля не отозвала сессию", round)
			}
			if _, err := env.sessions.Authenticate(ctx, rawToken); !errors.Is(err, session.ErrInvalid) {
				t.Fatalf("прогон %d: сессия после смены пароля действительна (%v)", round, err)
			}
			var reason string
			if err := env.schema.conn.QueryRow(ctx, `
				SELECT coalesce(revoked_reason, '') FROM sessions WHERE token_hash = $1`,
				hashBytes(rawToken)).Scan(&reason); err != nil {
				t.Fatalf("причина отзыва не прочитана: %v", err)
			}
			if reason != session.RevokedPasswordChange {
				t.Fatalf("прогон %d: причина отзыва %q", round, reason)
			}
		})
	}
}

// TestSessionCSRFRecoveryRacesWithMemberRemoval проверяет гонку восстановления
// с исключением участника: членство завершается, сессия отозвана.
func TestSessionCSRFRecoveryRacesWithMemberRemoval(t *testing.T) {
	for round := 0; round < 3; round++ {
		round := round
		t.Run("прогон", func(t *testing.T) {
			env := newSetupEnvironment(t)
			state := env.setupTwoMembers(t)
			ctx := testContext(t)
			rawMember := env.rawSessionToken(t, state.MemberClient)
			setSessionLegacy(t, ctx, env, rawMember, randomLegacyCSRF(t))

			var wg sync.WaitGroup
			var csrfResponse, removeResponse setupResponse
			wg.Add(2)
			go func() {
				defer wg.Done()
				csrfResponse = env.sessionCSRFAs(t, state.MemberClient)
			}()
			go func() {
				defer wg.Done()
				removeResponse = env.removeMemberAs(t, state.OwnerClient,
					state.OwnerCSRF, state.MemberMember)
			}()
			wg.Wait()

			if removeResponse.Status != http.StatusOK {
				t.Fatalf("прогон %d: исключение вернуло %d: %s",
					round, removeResponse.Status, removeResponse.string(t))
			}
			if csrfResponse.Status != http.StatusOK && csrfResponse.Status != http.StatusUnauthorized {
				t.Fatalf("прогон %d: восстановление вернуло %d: %s",
					round, csrfResponse.Status, csrfResponse.string(t))
			}
			if !sessionRevoked(t, ctx, env, rawMember) {
				t.Fatalf("прогон %d: исключение не отозвало сессию", round)
			}
			if _, err := env.sessions.Authenticate(ctx, rawMember); !errors.Is(err, session.ErrInvalid) {
				t.Fatalf("прогон %d: сессия исключённого действительна (%v)", round, err)
			}
			if active := env.activeSessionsFor(t, state.MemberAccount); active != 0 {
				t.Fatalf("прогон %d: у исключённого %d сессий", round, active)
			}
			if me := env.getAs(t, state.MemberClient, "/v1/me"); me.Status != http.StatusUnauthorized {
				t.Fatalf("прогон %d: /v1/me исключённого вернул %d", round, me.Status)
			}
		})
	}
}

// TestSessionCSRFBoundToSession проверяет, что CSRF одной сессии не принимается
// другой сессией того же аккаунта.
func TestSessionCSRFBoundToSession(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	ctx := testContext(t)

	var accountID string
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT id::text FROM accounts WHERE login = $1`, setupTestLogin,
	).Scan(&accountID); err != nil {
		t.Fatalf("аккаунт владельца не найден: %v", err)
	}
	first, err := env.sessions.Issue(ctx, accountID, session.ScopeFull)
	if err != nil {
		t.Fatalf("первая сессия не создана: %v", err)
	}
	second, err := env.sessions.Issue(ctx, accountID, session.ScopeFull)
	if err != nil {
		t.Fatalf("вторая сессия не создана: %v", err)
	}
	if first.CSRFToken == second.CSRFToken {
		t.Fatal("две сессии получили один CSRF")
	}
	firstClient := clientWithToken(t, env, first.Token)
	secondClient := clientWithToken(t, env, second.Token)

	cross := env.logoutAs(t, firstClient, second.CSRFToken)
	if cross.Status != http.StatusForbidden {
		t.Fatalf("чужой CSRF вернул %d, ожидался 403: %s",
			cross.Status, cross.string(t))
	}
	if me := env.getAs(t, firstClient, "/v1/me"); me.Status != http.StatusOK {
		t.Fatalf("отказ чужого CSRF изменил сессию: %d", me.Status)
	}
	if own := env.logoutAs(t, firstClient, first.CSRFToken); own.Status != http.StatusOK {
		t.Fatalf("свой CSRF вернул %d: %s", own.Status, own.string(t))
	}
	if me := env.getAs(t, secondClient, "/v1/me"); me.Status != http.StatusOK {
		t.Fatalf("выход первой сессии затронул вторую: %d", me.Status)
	}
}

// TestSessionCSRFOriginPolicy проверяет опциональный Origin: отсутствие
// разрешено (same-origin GET), чужой Origin запрещён, POST — 405.
func TestSessionCSRFOriginPolicy(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)

	noOrigin := env.sessionCSRFAs(t, env.client)
	if noOrigin.Status != http.StatusOK {
		t.Fatalf("GET без Origin вернул %d: %s", noOrigin.Status, noOrigin.string(t))
	}

	foreign := requestWithHeaders(t, env, env.client, http.MethodGet,
		"/v1/auth/session/csrf", map[string]string{"Origin": "https://evil.example"})
	if foreign.Status != http.StatusForbidden {
		t.Fatalf("чужой Origin вернул %d, ожидался 403: %s",
			foreign.Status, foreign.string(t))
	}

	allowed := requestWithHeaders(t, env, env.client, http.MethodGet,
		"/v1/auth/session/csrf", map[string]string{"Origin": setupTestOrigin})
	if allowed.Status != http.StatusOK {
		t.Fatalf("разрешённый Origin вернул %d: %s", allowed.Status, allowed.string(t))
	}

	post := requestWithHeaders(t, env, env.client, http.MethodPost,
		"/v1/auth/session/csrf", map[string]string{
			"Origin":       setupTestOrigin,
			"Content-Type": "application/json",
		})
	if post.Status != http.StatusMethodNotAllowed {
		t.Fatalf("POST /v1/auth/session/csrf вернул %d, ожидался 405", post.Status)
	}
}

func requestWithHeaders(t *testing.T, env *setupEnvironment, client *http.Client,
	method, path string, headers map[string]string,
) setupResponse {
	t.Helper()
	request, err := http.NewRequest(method, env.server.URL+path, nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	return env.do(t, client, request)
}

// TestSessionCSRFRecoveryAcrossProcessRestart проверяет, что восстановление не
// зависит от памяти процесса: новый экземпляр обработчика на той же схеме
// возвращает тот же токен.
func TestSessionCSRFRecoveryAcrossProcessRestart(t *testing.T) {
	first := newSetupEnvironment(t)
	first.setUpOwner(t)
	rawToken := first.rawSessionToken(t, first.client)
	before := first.sessionCSRFAs(t, first.client)
	if before.Status != http.StatusOK {
		t.Fatalf("восстановление до перезапуска вернуло %d: %s",
			before.Status, before.string(t))
	}
	tokenBefore, _ := before.json(t)["csrf_token"].(string)

	second := newSetupEnvironmentOn(t, first.schema)
	restarted := clientWithToken(t, second, rawToken)
	after := second.sessionCSRFAs(t, restarted)
	if after.Status != http.StatusOK {
		t.Fatalf("восстановление после перезапуска вернуло %d: %s",
			after.Status, after.string(t))
	}
	tokenAfter, _ := after.json(t)["csrf_token"].(string)
	if tokenBefore == "" || tokenAfter != tokenBefore {
		t.Fatal("после перезапуска вернулся другой CSRF")
	}
	mutation := second.logoutAs(t, restarted, tokenAfter)
	if mutation.Status != http.StatusOK {
		t.Fatalf("изменение после перезапуска вернуло %d: %s",
			mutation.Status, mutation.string(t))
	}
}

// TestSessionCSRFStaleTabAfterTransition проверяет сценарий вкладки, которая
// сохранила старый CSRF: изменение отклоняется, повторное чтение даёт новый
// токен, после чего изменение проходит.
func TestSessionCSRFStaleTabAfterTransition(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	ctx := testContext(t)
	rawToken := env.rawSessionToken(t, env.client)
	oldCSRF := randomLegacyCSRF(t)
	setSessionLegacy(t, ctx, env, rawToken, oldCSRF)

	recovered := env.sessionCSRFAs(t, env.client)
	if recovered.Status != http.StatusOK {
		t.Fatalf("переход вернул %d: %s", recovered.Status, recovered.string(t))
	}
	derived, _ := recovered.json(t)["csrf_token"].(string)

	stale := env.logoutAs(t, env.client, oldCSRF)
	if stale.Status != http.StatusForbidden {
		t.Fatalf("старый CSRF вернул %d, ожидался 403: %s", stale.Status, stale.string(t))
	}
	if me := env.getAs(t, env.client, "/v1/me"); me.Status != http.StatusOK {
		t.Fatal("отказ старого CSRF завершил сессию")
	}
	if fresh := env.logoutAs(t, env.client, derived); fresh.Status != http.StatusOK {
		t.Fatalf("новый CSRF вернул %d: %s", fresh.Status, fresh.string(t))
	}
}
