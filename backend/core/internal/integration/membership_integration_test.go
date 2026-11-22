//go:build integration

package integration

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

// TestMemberLeaveEndsMembership проверяет 6.4: добровольный выход завершает
// членство, освобождает слот, отзывает сессии и переводит аккаунт в
// pending_deletion с purge_due_at = ended_at + 720 часов.
func TestMemberLeaveEndsMembership(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	ownerBefore := env.readOwner(t)
	if active := env.activeSessionsFor(t, state.MemberAccount); active == 0 {
		t.Fatal("у участника нет активной сессии до выхода")
	}

	left := env.leaveAs(t, state.MemberClient, state.MemberCSRF)
	if left.Status != http.StatusOK {
		t.Fatalf("выход вернул %d: %s", left.Status, left.string(t))
	}
	if cache := left.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control выхода = %q", cache)
	}
	body := left.json(t)
	if body["status"] != "membership_ended" {
		t.Fatalf("status выхода = %v", body["status"])
	}
	if body["membership_id"] != state.MemberMember {
		t.Fatalf("membership_id = %v, ожидался %s", body["membership_id"], state.MemberMember)
	}
	endedAt := readTime(t, body, "ended_at")
	purgeDueAt := readTime(t, body, "purge_due_at")
	if purgeDueAt.Sub(endedAt) != 720*time.Hour {
		t.Fatalf("срок очистки = %s, ожидалось 720 часов", purgeDueAt.Sub(endedAt))
	}
	if cookie := responseCookie(t, left, session.CookieName); cookie != "" {
		t.Fatalf("выход не очистил cookie сессии: %q", cookie)
	}

	membership := env.readMembership(t, state.MemberMember)
	if membership.State != "ended" || membership.EndedAt == nil || membership.PurgeDueAt == nil {
		t.Fatalf("членство после выхода: state=%q ended_at=%v purge_due_at=%v",
			membership.State, membership.EndedAt, membership.PurgeDueAt)
	}
	if !membership.EndedAt.Equal(endedAt) || !membership.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatalf("время членства в БД (%s, %s) не совпадает с ответом (%s, %s)",
			membership.EndedAt, membership.PurgeDueAt, endedAt, purgeDueAt)
	}
	if membership.Slot != 2 {
		t.Fatalf("слот участника = %d, ожидался 2", membership.Slot)
	}

	account := env.readAccount(t, state.MemberAccount)
	if account.State != "pending_deletion" || account.PurgeDueAt == nil {
		t.Fatalf("аккаунт после выхода: state=%q purge_due_at=%v", account.State, account.PurgeDueAt)
	}
	if !account.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatalf("purge_due_at аккаунта %s не равен %s", account.PurgeDueAt, purgeDueAt)
	}

	ownerAfter := env.readOwner(t)
	if ownerAfter.OwnerMembership != ownerBefore.OwnerMembership ||
		ownerAfter.AccountID != ownerBefore.AccountID {
		t.Fatal("выход участника изменил владельца")
	}
	if membership := env.readMembership(t, state.OwnerMember); membership.State != "active" {
		t.Fatalf("членство владельца после выхода = %q", membership.State)
	}

	if active := env.activeSessionsFor(t, state.MemberAccount); active != 0 {
		t.Fatalf("после выхода осталось %d сессий участника", active)
	}
	reasons := env.sessionRevocationReasons(t, state.MemberAccount)
	if !slices.Contains(reasons, "membership_ended") {
		t.Fatalf("сессии участника не отозваны по причине membership_ended: %v", reasons)
	}
	if stale := env.meAs(t, state.MemberClient); stale.Status != http.StatusUnauthorized {
		t.Fatalf("старая сессия участника вернула %d, ожидался 401", stale.Status)
	}

	// Повторный вход даёт только export_only, и purge_due_at не продлевается.
	login := env.login(t, state.MemberClient, participantLogin, participantPassword)
	if login.Status != http.StatusOK {
		t.Fatalf("вход после выхода вернул %d: %s", login.Status, login.string(t))
	}
	if scope := login.json(t)["scope"]; scope != "export_only" {
		t.Fatalf("scope после выхода = %v, ожидался export_only", scope)
	}
	if login.json(t)["membership"] != nil {
		t.Fatalf("export_only-вход содержит членство: %v", login.json(t))
	}
	afterLogin := env.readAccount(t, state.MemberAccount)
	if !afterLogin.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatalf("вход продлил purge_due_at: %s -> %s", purgeDueAt, afterLogin.PurgeDueAt)
	}

	// Изменяющие маршруты недоступны в export_only.
	exportCSRF, _ := login.json(t)["csrf_token"].(string)
	blocked := env.leaveAs(t, state.MemberClient, exportCSRF)
	if blocked.Status != http.StatusForbidden {
		t.Fatalf("выход в export_only вернул %d, ожидался 403: %s",
			blocked.Status, blocked.string(t))
	}
	if blockedCode := blocked.json(t)["code"]; blockedCode != "forbidden" {
		t.Fatalf("код отказа export_only = %v", blockedCode)
	}

	// Логин занят до очистки: повторное приглашение требует другой логин.
	token, _, _ := env.createInvitation(t, state.OwnerCSRF)
	takenClient := env.newClient(t)
	takenCSRF := env.fetchAuthCSRF(t, takenClient)
	taken := env.activateInvitationAs(t, takenClient, takenCSRF, token,
		participantLogin, participantName, participantPassword)
	if taken.Status != http.StatusConflict || taken.json(t)["code"] != "login_unavailable" {
		t.Fatalf("повторный логин до очистки: %d %s", taken.Status, taken.string(t))
	}

	token, _, _ = env.createInvitation(t, state.OwnerCSRF)
	freshClient := env.newClient(t)
	freshCSRF := env.fetchAuthCSRF(t, freshClient)
	fresh := env.activateInvitationAs(t, freshClient, freshCSRF, token,
		"member-two", participantName, participantPassword)
	if fresh.Status != http.StatusCreated {
		t.Fatalf("активация нового логина вернула %d: %s", fresh.Status, fresh.string(t))
	}
	var slot int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT m.slot FROM memberships m JOIN accounts a ON a.id = m.account_id
		WHERE a.login = 'member-two' AND m.state = 'active'`).Scan(&slot); err != nil {
		t.Fatalf("не удалось прочитать слот нового участника: %v", err)
	}
	if slot != 2 {
		t.Fatalf("освобождённый слот не переиспользован: slot=%d", slot)
	}
	if active := env.countByState(t, "memberships", "active"); active != 2 {
		t.Fatalf("активных членств %d, ожидалось 2", active)
	}
}

// TestOwnerRemovesMember проверяет 6.4: исключение владельцем, идемпотентность,
// уведомление о причине и сроке, доступ исключённого только к export_only.
func TestOwnerRemovesMember(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	// Участник не может исключать.
	byMember := env.removeMemberAs(t, state.MemberClient, state.MemberCSRF, state.OwnerMember)
	if byMember.Status != http.StatusForbidden {
		t.Fatalf("участник исключил владельца: %d %s", byMember.Status, byMember.string(t))
	}

	removed := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if removed.Status != http.StatusOK {
		t.Fatalf("исключение вернуло %d: %s", removed.Status, removed.string(t))
	}
	body := removed.json(t)
	if body["status"] != "membership_ended" {
		t.Fatalf("status исключения = %v", body["status"])
	}
	endedAt := readTime(t, body, "ended_at")
	purgeDueAt := readTime(t, body, "purge_due_at")
	if purgeDueAt.Sub(endedAt) != 720*time.Hour {
		t.Fatalf("срок очистки исключённого = %s", purgeDueAt.Sub(endedAt))
	}

	membership := env.readMembership(t, state.MemberMember)
	if membership.State != "ended" || !membership.EndedAt.Equal(endedAt) ||
		!membership.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatalf("членство исключённого: state=%q ended=%v purge=%v",
			membership.State, membership.EndedAt, membership.PurgeDueAt)
	}
	account := env.readAccount(t, state.MemberAccount)
	if account.State != "pending_deletion" || !account.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatalf("аккаунт исключённого: state=%q purge=%v", account.State, account.PurgeDueAt)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active != 0 {
		t.Fatalf("после исключения осталось %d сессий", active)
	}
	if !slices.Contains(env.sessionRevocationReasons(t, state.MemberAccount), "membership_ended") {
		t.Fatal("сессии исключённого не отозваны по причине membership_ended")
	}

	items := env.notificationsOf(t, state.MemberAccount)
	if !hasNotification(items, "membership_excluded", "reason", "excluded") {
		t.Fatalf("исключённый не получил уведомление: %v", items)
	}
	for _, item := range items {
		if item["kind"] != "membership_excluded" {
			continue
		}
		if item["access"] != "export_only" {
			t.Fatalf("уведомление не сообщает export_only: %v", item)
		}
		if item["purge_due_at"] != purgeDueAt.Format(time.RFC3339Nano) {
			t.Fatalf("срок в уведомлении = %v, ожидался %s", item["purge_due_at"], purgeDueAt)
		}
	}

	// Повторное исключение идемпотентно и не перезаписывает сроки.
	repeated := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if repeated.Status != http.StatusOK {
		t.Fatalf("повторное исключение вернуло %d: %s", repeated.Status, repeated.string(t))
	}
	if status := repeated.json(t)["status"]; status != "membership_already_ended" {
		t.Fatalf("status повторного исключения = %v", status)
	}
	repeatedBody := repeated.json(t)
	if !readTime(t, repeatedBody, "ended_at").Equal(endedAt) ||
		!readTime(t, repeatedBody, "purge_due_at").Equal(purgeDueAt) {
		t.Fatal("повторное исключение перезаписало сроки")
	}
	afterRepeat := env.readMembership(t, state.MemberMember)
	if !afterRepeat.EndedAt.Equal(endedAt) || !afterRepeat.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatal("БД перезаписала сроки повторным исключением")
	}
	if count := env.countByState(t, "memberships", "ended"); count != 1 {
		t.Fatalf("завершённых членств %d, ожидалось 1", count)
	}

	// Владельца нельзя исключить, чужое членство не найдено.
	ownerTarget := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.OwnerMember)
	if ownerTarget.Status != http.StatusConflict ||
		ownerTarget.json(t)["code"] != "cannot_remove_owner" {
		t.Fatalf("исключение владельца: %d %s", ownerTarget.Status, ownerTarget.string(t))
	}
	unknown := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF,
		"11111111-1111-1111-1111-111111111111")
	if unknown.Status != http.StatusNotFound || unknown.json(t)["code"] != "not_found" {
		t.Fatalf("неизвестное членство: %d %s", unknown.Status, unknown.string(t))
	}
	foreign := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF,
		env.insertForeignMembership(t))
	if foreign.Status != http.StatusNotFound || foreign.json(t)["code"] != "not_found" {
		t.Fatalf("членство чужого пространства: %d %s", foreign.Status, foreign.string(t))
	}

	// Исключённый видит уведомление в export_only, но не пространство.
	excludedClient := env.newClient(t)
	login := env.login(t, excludedClient, participantLogin, participantPassword)
	if login.Status != http.StatusOK {
		t.Fatalf("вход исключённого вернул %d: %s", login.Status, login.string(t))
	}
	loginBody := login.json(t)
	if loginBody["scope"] != "export_only" || loginBody["membership"] != nil {
		t.Fatalf("исключённый получил доступ к пространству: %v", loginBody)
	}
	me := env.meAs(t, excludedClient)
	if me.Status != http.StatusOK {
		t.Fatalf("GET /v1/me исключённого вернул %d", me.Status)
	}
	access, _ := me.json(t)["access"].(map[string]any)
	if access["state"] != "pending_deletion" {
		t.Fatalf("состояние доступа исключённого = %v", access["state"])
	}
	notifications := env.notificationsAs(t, excludedClient)
	if notifications.Status != http.StatusOK {
		t.Fatalf("GET /v1/notifications вернул %d: %s", notifications.Status, notifications.string(t))
	}
	if cache := notifications.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control уведомлений = %q", cache)
	}
	list, _ := notifications.json(t)["notifications"].([]any)
	if len(list) == 0 {
		t.Fatalf("исключённый не видит уведомлений: %s", notifications.string(t))
	}
	foundExcluded := false
	for _, raw := range list {
		item, _ := raw.(map[string]any)
		if item["kind"] == "membership_excluded" {
			foundExcluded = true
			payload, _ := item["payload"].(map[string]any)
			if payload["access"] != "export_only" {
				t.Fatalf("payload уведомления = %v", payload)
			}
		}
	}
	if !foundExcluded {
		t.Fatalf("в списке нет membership_excluded: %s", notifications.string(t))
	}
	if again := env.leaveAs(t, excludedClient, loginBody["csrf_token"].(string)); again.Status != http.StatusForbidden {
		t.Fatalf("выход в export_only после исключения вернул %d", again.Status)
	}

	// Вход исключённого не продлевает срок очистки.
	if after := env.readAccount(t, state.MemberAccount); !after.PurgeDueAt.Equal(purgeDueAt) {
		t.Fatalf("вход исключённого продлил purge_due_at: %s -> %s", purgeDueAt, after.PurgeDueAt)
	}
}

// TestOwnerCannotLeave проверяет 6.5: владелец не может выйти ни до, ни во
// время передачи; после подтверждения прежний владелец выходит как участник.
func TestOwnerCannotLeave(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	ownerBefore := env.readOwner(t)
	leaving := env.leaveAs(t, state.OwnerClient, state.OwnerCSRF)
	if leaving.Status != http.StatusConflict ||
		leaving.json(t)["code"] != "owner_cannot_leave" {
		t.Fatalf("выход владельца: %d %s", leaving.Status, leaving.string(t))
	}
	ownerAfter := env.readOwner(t)
	if ownerAfter.OwnerMembership != ownerBefore.OwnerMembership ||
		ownerAfter.AccountState != "active" {
		t.Fatal("отказ выхода изменил владельца или аккаунт")
	}
	if active := env.activeSessionsFor(t, state.OwnerAccount); active == 0 {
		t.Fatal("отказ выхода отозвал сессии владельца")
	}

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}
	duringTransfer := env.leaveAs(t, state.OwnerClient, state.OwnerCSRF)
	if duringTransfer.Status != http.StatusConflict ||
		duringTransfer.json(t)["code"] != "owner_cannot_leave" {
		t.Fatalf("выход владельца при передаче: %d %s",
			duringTransfer.Status, duringTransfer.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "pending" {
		t.Fatalf("отказ выхода изменил передачу: %q", transfer.State)
	}

	confirmed := env.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if confirmed.Status != http.StatusOK {
		t.Fatalf("подтверждение вернуло %d: %s", confirmed.Status, confirmed.string(t))
	}
	formerOwnerClient := env.newClient(t)
	formerOwnerCSRF := env.loginOwner(t, formerOwnerClient, setupTestPassword)
	formerOwnerLeave := env.leaveAs(t, formerOwnerClient, formerOwnerCSRF)
	if formerOwnerLeave.Status != http.StatusOK {
		t.Fatalf("прежний владелец не смог выйти как участник: %d %s",
			formerOwnerLeave.Status, formerOwnerLeave.string(t))
	}
	if membership := env.readMembership(t, state.OwnerMember); membership.State != "ended" {
		t.Fatalf("членство прежнего владельца = %q", membership.State)
	}

	newOwnerClient := env.newClient(t)
	newOwnerCSRF := env.loginParticipant(t, newOwnerClient)
	newOwnerLeave := env.leaveAs(t, newOwnerClient, newOwnerCSRF)
	if newOwnerLeave.Status != http.StatusConflict ||
		newOwnerLeave.json(t)["code"] != "owner_cannot_leave" {
		t.Fatalf("выход нового владельца: %d %s", newOwnerLeave.Status, newOwnerLeave.string(t))
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.MemberMember {
		t.Fatalf("отказ выхода сменил владельца на %s", owner)
	}
}

// TestMembershipRoutesSecurityBoundaries проверяет общие требования к
// изменяющим маршрутам выхода и исключения.
func TestMembershipRoutesSecurityBoundaries(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	request := func(client *http.Client, method, path, csrf string, mutate func(*http.Request)) setupResponse {
		req, err := http.NewRequest(method, env.server.URL+path, nil)
		if err != nil {
			t.Fatalf("запрос не создан: %v", err)
		}
		req.Header.Set("Origin", setupTestOrigin)
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if mutate != nil {
			mutate(req)
		}
		return env.do(t, client, req)
	}

	noOrigin := request(state.MemberClient, http.MethodPost, "/v1/membership/leave",
		state.MemberCSRF, func(r *http.Request) { r.Header.Del("Origin") })
	if noOrigin.Status != http.StatusForbidden {
		t.Fatalf("выход без Origin вернул %d", noOrigin.Status)
	}
	noCSRF := request(state.MemberClient, http.MethodPost, "/v1/membership/leave",
		"", nil)
	if noCSRF.Status != http.StatusForbidden {
		t.Fatalf("выход без CSRF вернул %d", noCSRF.Status)
	}
	wrongType := request(state.MemberClient, http.MethodPost, "/v1/membership/leave",
		state.MemberCSRF, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	if wrongType.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("выход text/plain вернул %d", wrongType.Status)
	}
	anonymous := request(env.newClient(t), http.MethodPost, "/v1/membership/leave",
		"", nil)
	if anonymous.Status != http.StatusUnauthorized {
		t.Fatalf("выход без сессии вернул %d", anonymous.Status)
	}
	badID := request(state.OwnerClient, http.MethodDelete, "/v1/members/not-a-uuid",
		state.OwnerCSRF, nil)
	if badID.Status != http.StatusNotFound {
		t.Fatalf("некорректный id вернул %d, ожидался 404", badID.Status)
	}
	if membership := env.readMembership(t, state.MemberMember); membership.State != "active" {
		t.Fatalf("неудачные запросы завершили членство: %q", membership.State)
	}
}

// TestExpiredTransferDoesNotBlockComposition проверяет 6.3: запрет изменения
// состава действует только 24 часа. Просроченная строка, ещё не переведённая
// в expired отдельным вызовом, не мешает выходу и новому приглашению.
func TestExpiredTransferDoesNotBlockComposition(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	env.clock.Advance(24*time.Hour + time.Minute)

	left := env.leaveAs(t, state.MemberClient, state.MemberCSRF)
	if left.Status != http.StatusOK {
		t.Fatalf("выход после просрочки вернул %d: %s", left.Status, left.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "pending" {
		t.Fatalf("выход изменил состояние просроченной передачи: %q", transfer.State)
	}

	invited := env.createInvitationAs(t, state.OwnerClient, state.OwnerCSRF)
	if invited.Status != http.StatusCreated {
		t.Fatalf("приглашение после просрочки вернуло %d: %s", invited.Status, invited.string(t))
	}
}
