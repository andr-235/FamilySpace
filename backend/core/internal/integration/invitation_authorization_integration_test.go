//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/invitation"
	"github.com/andr-235/familyspace/core/internal/session"
)

func TestInvitationParticipantCannotUseOwnerActions(t *testing.T) {
	env := newSetupEnvironment(t)
	participantClient, participantCSRF, _ := env.activateParticipant(t)

	for _, test := range []struct {
		name       string
		response   setupResponse
		wantCode   string
		wantStatus int
	}{
		{
			name:       "создание приглашения участником",
			response:   env.createInvitationAs(t, participantClient, participantCSRF),
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			name:       "отзыв приглашения участником",
			response:   env.revokeInvitationAs(t, participantClient, participantCSRF),
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.response.Status != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d (%s)", test.response.Status, test.wantStatus, test.response.string(t))
			}
			if test.response.json(t)["code"] != test.wantCode {
				t.Fatalf("код ошибки = %v, ожидался %q", test.response.json(t)["code"], test.wantCode)
			}
		})
	}
}

func TestInvitationOwnerActionsRequireWorkingSession(t *testing.T) {
	t.Run("без сессии", func(t *testing.T) {
		env := newSetupEnvironment(t)
		env.setUpOwner(t)
		response := env.createInvitationAs(t, env.newClient(t), "")
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("код = %d, ожидался 401 (%s)", response.Status, response.string(t))
		}
	})

	t.Run("отозванная сессия", func(t *testing.T) {
		env := newSetupEnvironment(t)
		ownerCSRF := env.setUpOwner(t)
		if _, err := env.schema.conn.Exec(testContext(t), `
			UPDATE sessions SET revoked_at = now(), revoked_reason = 'logout'
			WHERE revoked_at IS NULL`); err != nil {
			t.Fatalf("не удалось отозвать сессии: %v", err)
		}
		response := env.createInvitationAs(t, env.client, ownerCSRF)
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("код = %d, ожидался 401 (%s)", response.Status, response.string(t))
		}
	})

	t.Run("export_only", func(t *testing.T) {
		env := newSetupEnvironment(t)
		ownerCSRF := env.setUpOwner(t)
		if _, err := env.schema.conn.Exec(testContext(t), `
			UPDATE accounts
			SET state = 'pending_deletion', purge_due_at = now() + interval '720 hours'
			WHERE login = $1`, setupTestLogin); err != nil {
			t.Fatalf("не удалось перевести владельца в export_only: %v", err)
		}
		response := env.createInvitationAs(t, env.client, ownerCSRF)
		if response.Status != http.StatusForbidden {
			t.Fatalf("код = %d, ожидался 403 (%s)", response.Status, response.string(t))
		}
		revoke := env.revokeInvitationAs(t, env.client, ownerCSRF)
		if revoke.Status != http.StatusForbidden {
			t.Fatalf("отзыв в export_only: код %d, ожидался 403", revoke.Status)
		}
		if count := env.invitationCount(t, "active"); count != 0 {
			t.Fatalf("в export_only создано приглашение")
		}
	})
}

func TestInvitationOwnerActionsRequireOriginAndCSRF(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	tests := []struct {
		name       string
		origin     string
		csrf       string
		wantStatus int
	}{
		{name: "без Origin", origin: "", csrf: ownerCSRF, wantStatus: http.StatusForbidden},
		{name: "чужой Origin", origin: "http://evil.example", csrf: ownerCSRF, wantStatus: http.StatusForbidden},
		{name: "Origin null", origin: "null", csrf: ownerCSRF, wantStatus: http.StatusForbidden},
		{name: "без CSRF", origin: setupTestOrigin, csrf: "", wantStatus: http.StatusForbidden},
		{name: "чужой CSRF", origin: setupTestOrigin, csrf: "wrong-token", wantStatus: http.StatusForbidden},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/invitations",
				strings.NewReader("{}"))
			if err != nil {
				t.Fatalf("запрос не создан: %v", err)
			}
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			request.Header.Set("Content-Type", "application/json")
			if test.csrf != "" {
				request.Header.Set(session.CSRFHeader, test.csrf)
			}
			response := env.do(t, env.client, request)
			if response.Status != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d (%s)", response.Status, test.wantStatus, response.string(t))
			}
			if response.json(t)["code"] != "origin_not_allowed" && response.json(t)["code"] != "csrf_invalid" {
				t.Fatalf("код ошибки = %v", response.json(t)["code"])
			}
			if count := env.invitationCount(t, "active"); count != 0 {
				t.Fatal("небезопасный запрос создал приглашение")
			}
		})
	}
}

func TestInvitationRoleComesFromOwnerPointerNotSlot(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	participantClient, participantCSRF, _ := env.activateParticipant(t)

	// Смена указателя владельца без изменения аккаунтов: роль определяется
	// spaces.owner_membership_id, а не номером слота.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces sp
		SET owner_membership_id = (
			SELECT m.id FROM memberships m
			WHERE m.space_id = sp.id AND m.slot = 2 AND m.state = 'active'
		)`); err != nil {
		t.Fatalf("не удалось сменить указатель владельца: %v", err)
	}

	oldOwner := env.revokeInvitationAs(t, env.client, ownerCSRF)
	if oldOwner.Status != http.StatusForbidden {
		t.Fatalf("прежний владелец получил %d, ожидался 403", oldOwner.Status)
	}
	newOwner := env.revokeInvitationAs(t, participantClient, participantCSRF)
	if newOwner.Status != http.StatusOK {
		t.Fatalf("новый владелец получил %d, ожидался 200 (%s)", newOwner.Status, newOwner.string(t))
	}
}

func TestInvitationServiceRejectsForeignActor(t *testing.T) {
	env := newSetupEnvironment(t)
	env.activateParticipant(t)
	owner := env.readOwner(t)

	tests := []struct {
		name  string
		actor invitation.Actor
	}{
		{
			name: "чужое пространство",
			actor: invitation.Actor{
				AccountID:    owner.AccountID,
				MembershipID: owner.MembershipID,
				SpaceID:      "00000000-0000-0000-0000-000000000000",
			},
		},
		{
			name: "чужой аккаунт",
			actor: invitation.Actor{
				AccountID:    "00000000-0000-0000-0000-000000000000",
				MembershipID: owner.MembershipID,
				SpaceID:      owner.SpaceID,
			},
		},
		{
			name: "чужое членство",
			actor: invitation.Actor{
				AccountID:    owner.AccountID,
				MembershipID: "00000000-0000-0000-0000-000000000000",
				SpaceID:      owner.SpaceID,
			},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			if _, err := env.invitations.Create(testContext(t), test.actor); !errors.Is(err, invitation.ErrNotOwner) {
				t.Fatalf("ошибка = %v, ожидалась ErrNotOwner", err)
			}
			if _, err := env.invitations.RevokeCurrent(testContext(t), test.actor); !errors.Is(err, invitation.ErrNotOwner) {
				t.Fatalf("отзыв: ошибка = %v, ожидалась ErrNotOwner", err)
			}
		})
	}
}

func TestInvitationRejectsEndedMembership(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)
	participantClient, participantCSRF, _ := env.activateParticipant(t)

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE memberships
		SET state = 'ended', ended_at = now(), purge_due_at = now() + interval '720 hours'
		WHERE account_id = (SELECT id FROM accounts WHERE login = $1)`, participantLogin); err != nil {
		t.Fatalf("не удалось завершить членство участника: %v", err)
	}
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE accounts
		SET state = 'pending_deletion', purge_due_at = now() + interval '720 hours'
		WHERE login = $1`, participantLogin); err != nil {
		t.Fatalf("не удалось перевести участника в pending_deletion: %v", err)
	}

	me := env.meAs(t, participantClient)
	if me.Status != http.StatusOK {
		t.Fatalf("/v1/me участника вернул %d", me.Status)
	}
	if me.json(t)["scope"] != session.ScopeExportOnly {
		t.Fatalf("scope = %v, ожидался export_only", me.json(t)["scope"])
	}
	response := env.createInvitationAs(t, participantClient, participantCSRF)
	if response.Status != http.StatusForbidden {
		t.Fatalf("код = %d, ожидался 403", response.Status)
	}
}

func TestInvitationRejectedDuringPendingOwnershipTransfer(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	// Фикстура создаёт второго участника и pending-передачу напрямую в БД:
	// раздел 6 не реализован, но запрет изменения состава уже обязателен.
	ctx := testContext(t)
	spaceID := env.readOwner(t).SpaceID
	var dummyAccount, dummyMembership string
	if err := env.schema.conn.QueryRow(ctx, `
		INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
		VALUES ('dummy.participant', 'Тестовый участник', $1, now(), 'active')
		RETURNING id`, hashOf("dummy-participant")).Scan(&dummyAccount); err != nil {
		t.Fatalf("не удалось создать фикстуру участника: %v", err)
	}
	if err := env.schema.conn.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias, joined_at)
		VALUES ($1, $2, 2, 'active', 'Участник 2', now())
		RETURNING id`, spaceID, dummyAccount).Scan(&dummyMembership); err != nil {
		t.Fatalf("не удалось создать фикстуру членства: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx, `
		INSERT INTO ownership_transfers
			(space_id, from_membership_id, to_membership_id, initiated_at, expires_at, state)
		SELECT $1, sp.owner_membership_id, $2, now(), now() + interval '24 hours', 'pending'
		FROM spaces sp WHERE sp.id = $1`, spaceID, dummyMembership); err != nil {
		t.Fatalf("не удалось создать передачу владения: %v", err)
	}

	create := env.createInvitationAs(t, env.client, ownerCSRF)
	if create.Status != http.StatusConflict || create.json(t)["code"] != "ownership_transfer_pending" {
		t.Fatalf("выпуск: %d %v", create.Status, create.json(t))
	}
	revoke := env.revokeInvitationAs(t, env.client, ownerCSRF)
	if revoke.Status != http.StatusConflict || revoke.json(t)["code"] != "ownership_transfer_pending" {
		t.Fatalf("отзыв: %d %v", revoke.Status, revoke.json(t))
	}

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	activation := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if activation.Status != http.StatusConflict || activation.json(t)["code"] != "ownership_transfer_pending" {
		t.Fatalf("активация: %d %v", activation.Status, activation.json(t))
	}
	if accounts := env.count(t, "accounts"); accounts != 2 {
		t.Fatalf("аккаунтов = %d, ожидались владелец и фикстура", accounts)
	}
}

func TestInvitationReturns503WhenPostgresUnavailable(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	brokenConfig, err := pgxpool.ParseConfig(env.schema.dsn)
	if err != nil {
		t.Fatalf("не удалось разобрать DSN: %v", err)
	}
	brokenPool, err := pgxpool.NewWithConfig(context.Background(), brokenConfig)
	if err != nil {
		t.Fatalf("не удалось создать второй пул: %v", err)
	}
	brokenPool.Close()

	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: "core-api", Version: "test", Commit: "test"},
		Checker: health.NewChecker(health.Check{Name: "database", Probe: env.pool.Ping}),
		Logger:  slog.New(slog.NewJSONHandler(env.logs, nil)),
		Auth: &httpapi.AuthDeps{
			Service:         env.authService,
			Sessions:        env.sessions,
			Issuer:          env.issuer,
			Access:          httpapi.NewSetupAccess(nil),
			Limiter:         env.authLimiter,
			Recovery:        env.recoveryService,
			RecoveryLimiter: env.recoveryLimiter,
		},
		Invitation: &httpapi.InvitationDeps{
			Service:  invitation.New(brokenPool),
			Sessions: env.sessions,
		},
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/invitations", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(session.CSRFHeader, ownerCSRF)
	request.AddCookie(&http.Cookie{Name: session.CookieName, Value: sessionCookieValue(t, env)})

	response := doAgainst(t, &http.Client{Timeout: 10 * time.Second}, request)
	if response.Status != http.StatusServiceUnavailable {
		t.Fatalf("код = %d, ожидался 503 (%s)", response.Status, response.string(t))
	}
	if response.json(t)["code"] != "unavailable" {
		t.Fatalf("код ошибки = %v", response.json(t)["code"])
	}
}

// sessionCookieValue читает токен сессии прямо из cookie jar: значение не
// печатается и используется только для запроса к тестовому обработчику.
func sessionCookieValue(t *testing.T, env *setupEnvironment) string {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, env.server.URL+"/v1/me", nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	cookies := env.client.Jar.Cookies(request.URL)
	for _, cookie := range cookies {
		if cookie.Name == session.CookieName {
			return cookie.Value
		}
	}
	t.Fatal("cookie сессии не найдена")
	return ""
}
