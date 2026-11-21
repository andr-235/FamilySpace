//go:build integration

package integration

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/invitation"
)

func TestInvitationCreateStoresOnlySHA256And48Hours(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	token, createdAt, expiresAt := env.createInvitation(t, ownerCSRF)

	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != invitation.TokenBytes {
		t.Fatalf("токен не содержит %d байт: len=%d err=%v", invitation.TokenBytes, len(decoded), err)
	}
	if len(token) != invitation.TokenLength {
		t.Fatalf("длина токена = %d, ожидалось %d", len(token), invitation.TokenLength)
	}

	row := env.invitationByToken(t, token)
	if row.State != "active" {
		t.Fatalf("state = %q, ожидался active", row.State)
	}
	if !bytes.Equal(row.TokenHash, tokenHash(token)) {
		t.Fatal("в базе не SHA-256 токена")
	}
	if len(row.TokenHash) != 32 {
		t.Fatalf("длина token_hash = %d, ожидалось 32", len(row.TokenHash))
	}
	if row.UsedAt != nil || row.RevokedAt != nil {
		t.Fatalf("активное приглашение имеет used_at=%v revoked_at=%v", row.UsedAt, row.RevokedAt)
	}
	if got := row.ExpiresAt.Sub(row.CreatedAt); got != invitation.TTL {
		t.Fatalf("срок действия = %s, ожидалось %s", got, invitation.TTL)
	}
	// PostgreSQL хранит время с точностью до микросекунды, поэтому значения
	// ответа и базы сравниваются в пределах микросекунды.
	if row.CreatedAt.Sub(createdAt).Abs() >= time.Microsecond ||
		row.ExpiresAt.Sub(expiresAt).Abs() >= time.Microsecond {
		t.Fatalf("время в ответе и базе различается: ответ %s/%s, база %s/%s",
			createdAt, expiresAt, row.CreatedAt, row.ExpiresAt)
	}

	// Сырой токен не хранится ни в одном столбце приглашения.
	var rawMatches int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM invitations WHERE token_hash = convert_to($1, 'UTF8')`,
		token).Scan(&rawMatches); err != nil {
		t.Fatalf("не удалось проверить отсутствие сырого токена: %v", err)
	}
	if rawMatches != 0 {
		t.Fatal("сырой токен найден в token_hash")
	}

	if count := env.invitationCount(t, "active"); count != 1 {
		t.Fatalf("активных приглашений = %d, ожидалось 1", count)
	}
}

func TestInvitationCreateRevokesPreviousAndKeepsSingleActive(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	first, _, _ := env.createInvitation(t, ownerCSRF)
	second, _, _ := env.createInvitation(t, ownerCSRF)
	if first == second {
		t.Fatal("повторный выпуск вернул тот же токен")
	}

	firstRow := env.invitationByToken(t, first)
	secondRow := env.invitationByToken(t, second)
	if firstRow.State != "revoked" || firstRow.RevokedAt == nil {
		t.Fatalf("прежнее приглашение: state=%q revoked_at=%v", firstRow.State, firstRow.RevokedAt)
	}
	if firstRow.UsedAt != nil {
		t.Fatal("отозванное приглашение помечено использованным")
	}
	if secondRow.State != "active" {
		t.Fatalf("новое приглашение: state=%q, ожидался active", secondRow.State)
	}
	if active := env.invitationCount(t, "active"); active != 1 {
		t.Fatalf("активных приглашений = %d, ожидалось 1", active)
	}
	if revoked := env.invitationCount(t, "revoked"); revoked != 1 {
		t.Fatalf("отозванных приглашений = %d, ожидалось 1", revoked)
	}

	// Отозванный токен не активируется и не создаёт аккаунт.
	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	response := env.activateInvitationAs(t, client, csrfToken, first,
		participantLogin, participantName, participantPassword)
	if response.Status != http.StatusConflict {
		t.Fatalf("активация отозванного токена вернула %d: %s", response.Status, response.string(t))
	}
	if response.json(t)["code"] != "invitation_invalid" {
		t.Fatalf("код ошибки = %v, ожидался invitation_invalid", response.json(t)["code"])
	}
	if accounts := env.count(t, "accounts"); accounts != 1 {
		t.Fatalf("аккаунтов = %d, ожидался только владелец", accounts)
	}
}

func TestInvitationRevokeIsIdempotentAndKeepsUsedInvitation(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	response := env.revokeInvitationAs(t, env.client, ownerCSRF)
	if response.Status != http.StatusOK {
		t.Fatalf("отзыв вернул %d: %s", response.Status, response.string(t))
	}
	if response.json(t)["status"] != "invitation_revoked" {
		t.Fatalf("статус = %v, ожидался invitation_revoked", response.json(t)["status"])
	}
	if row := env.invitationByToken(t, token); row.State != "revoked" || row.RevokedAt == nil {
		t.Fatalf("после отзыва state=%q revoked_at=%v", row.State, row.RevokedAt)
	}

	repeat := env.revokeInvitationAs(t, env.client, ownerCSRF)
	if repeat.Status != http.StatusOK {
		t.Fatalf("повторный отзыв вернул %d: %s", repeat.Status, repeat.string(t))
	}
	if repeat.json(t)["status"] != "no_active_invitation" {
		t.Fatalf("повторный отзыв: статус = %v", repeat.json(t)["status"])
	}

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	activation := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if activation.Status != http.StatusConflict {
		t.Fatalf("активация отозванного приглашения вернула %d", activation.Status)
	}

	// После успешной активации отзыв не трогает использованное приглашение и
	// созданное членство.
	env2 := newSetupEnvironment(t)
	ownerCSRF2 := env2.setUpOwner(t)
	_, _, usedToken := env2.activateParticipant(t)
	usedRow := env2.invitationByToken(t, usedToken)
	if usedRow.State != "used" {
		t.Fatalf("использованное приглашение state=%q", usedRow.State)
	}
	again := env2.revokeInvitationAs(t, env2.client, ownerCSRF2)
	if again.Status != http.StatusOK || again.json(t)["status"] != "no_active_invitation" {
		t.Fatalf("отзыв после активации: %d %v", again.Status, again.json(t))
	}
	if row := env2.invitationByToken(t, usedToken); row.State != "used" || row.UsedAt == nil {
		t.Fatalf("использованное приглашение изменено: state=%q used_at=%v", row.State, row.UsedAt)
	}
	if accounts, memberships := env2.count(t, "accounts"), env2.count(t, "memberships"); accounts != 2 || memberships != 2 {
		t.Fatalf("после отзыва accounts=%d memberships=%d, ожидались 2/2", accounts, memberships)
	}
}

func TestInvitationCreateRejectsFullSpaceWithoutRevoking(t *testing.T) {
	env := newSetupEnvironment(t)
	env.activateParticipant(t)

	// Приглашение уже погашено, слотов нет: выпуск отклоняется, новых строк
	// приглашений не появляется.
	before := env.count(t, "invitations")
	response := env.createInvitationAs(t, env.client, env.ownerCSRFToken(t))
	if response.Status != http.StatusConflict {
		t.Fatalf("выпуск в заполненном пространстве вернул %d: %s", response.Status, response.string(t))
	}
	if response.json(t)["code"] != "space_full" {
		t.Fatalf("код = %v, ожидался space_full", response.json(t)["code"])
	}
	if after := env.count(t, "invitations"); after != before {
		t.Fatalf("количество приглашений изменилось: %d → %d", before, after)
	}
}

func TestInvitationCreateRollsBackOnInsertFailure(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	first, _, _ := env.createInvitation(t, ownerCSRF)

	env.installFailTrigger(t, "fail_invitation_insert", "invitations", "BEFORE INSERT", "")
	response := env.createInvitationAs(t, env.client, ownerCSRF)
	if response.Status != http.StatusServiceUnavailable {
		t.Fatalf("выпуск с инъецированным отказом вернул %d: %s", response.Status, response.string(t))
	}

	// Отзыв прежнего приглашения и вставка нового откатились вместе.
	if row := env.invitationByToken(t, first); row.State != "active" {
		t.Fatalf("прежнее приглашение после отката state=%q, ожидался active", row.State)
	}
	if active := env.invitationCount(t, "active"); active != 1 {
		t.Fatalf("активных приглашений после отката = %d, ожидалось 1", active)
	}

	env.dropFailTrigger(t, "fail_invitation_insert", "invitations")
	recovered := env.createInvitationAs(t, env.client, ownerCSRF)
	if recovered.Status != http.StatusCreated {
		t.Fatalf("выпуск после снятия инъекции вернул %d: %s", recovered.Status, recovered.string(t))
	}
}

func TestInvitationCreateForbiddenWhenSpaceNotActive(t *testing.T) {
	states := []struct {
		state      string
		statement  string
		wantStatus int
		wantCode   string
	}{
		{
			state: "pending_deletion",
			statement: `UPDATE spaces
				SET state = 'pending_deletion',
				    deletion_started_at = now(),
				    purge_not_before = now() + interval '720 hours',
				    purge_effective_at = now() + interval '720 hours'`,
			wantStatus: http.StatusConflict,
			wantCode:   "space_inactive",
		},
		{
			state: "purging",
			statement: `UPDATE spaces
				SET state = 'purging',
				    deletion_started_at = now(),
				    purge_not_before = now() + interval '720 hours',
				    purge_effective_at = now() + interval '720 hours',
				    purge_started_at = now()`,
			// Сессия пересчитывается на каждом запросе: purging даёт export_only,
			// поэтому действие владельца отклоняется как недостаточная роль.
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			state: "purged",
			statement: `UPDATE spaces
				SET state = 'purged',
				    deletion_started_at = now(),
				    purge_not_before = now() + interval '720 hours',
				    purge_effective_at = now() + interval '720 hours',
				    purge_started_at = now(),
				    purged_at = now()`,
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
	}

	for _, test := range states {
		test := test
		t.Run(test.state, func(t *testing.T) {
			env := newSetupEnvironment(t)
			ownerCSRF := env.setUpOwner(t)
			if _, err := env.schema.conn.Exec(testContext(t), test.statement); err != nil {
				t.Fatalf("не удалось перевести пространство в %s: %v", test.state, err)
			}

			response := env.createInvitationAs(t, env.client, ownerCSRF)
			if response.Status != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d (%s)", response.Status, test.wantStatus, response.string(t))
			}
			if response.json(t)["code"] != test.wantCode {
				t.Fatalf("код ошибки = %v, ожидался %q", response.json(t)["code"], test.wantCode)
			}
			if count := env.invitationCount(t, "active"); count != 0 {
				t.Fatalf("в состоянии %s создано активное приглашение", test.state)
			}
		})
	}
}

func TestInvitationTokensAreUniqueAcrossReissue(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	seen := make(map[string]struct{}, 20)
	for index := 0; index < 20; index++ {
		token, _, _ := env.createInvitation(t, ownerCSRF)
		if _, exists := seen[token]; exists {
			t.Fatal("перевыпуск вернул повторяющийся токен")
		}
		seen[token] = struct{}{}
		if active := env.invitationCount(t, "active"); active != 1 {
			t.Fatalf("после %d выпусков активных приглашений %d", index+1, active)
		}
	}
	if revoked := env.invitationCount(t, "revoked"); revoked != 19 {
		t.Fatalf("отозванных приглашений = %d, ожидалось 19", revoked)
	}
}

// ownerCSRFToken возвращает CSRF текущей сессии владельца, читая /v1/me и
// используя сохранённую ранее пару. Значение хранится в окружении после
// настройки, чтобы тесты не выполняли повторный вход без необходимости.
func (e *setupEnvironment) ownerCSRFToken(t *testing.T) string {
	t.Helper()
	if e.ownerCSRF == "" {
		t.Fatal("CSRF владельца не сохранён окружением")
	}
	return e.ownerCSRF
}
