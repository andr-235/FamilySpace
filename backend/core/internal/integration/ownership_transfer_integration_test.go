//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

// TestOwnershipTransferLifecycle проверяет полный цикл 6.1–6.2: инициацию
// владельцем с повторной проверкой пароля, отзыв приглашений, подтверждение
// участником, атомарную смену owner_membership_id, отзыв сессий обоих и
// уведомления. Роль определяется указателем владельца, а не номером слота.
func TestOwnershipTransferLifecycle(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	// Активное приглашение должно быть отозвано инициацией. При двух активных
	// участниках API не выпускает приглашение, поэтому строка создаётся прямой
	// вставкой: проверяется защитный путь транзакции.
	invitationID := env.insertActiveInvitation(t, state.SpaceID)

	started := env.clock.Now()
	initiated := env.initiateTransferAs(t, state.OwnerClient,
		state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация передачи вернула %d: %s", initiated.Status, initiated.string(t))
	}
	if cache := initiated.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	body := initiated.json(t)
	if body["status"] != "ownership_transfer_pending" {
		t.Fatalf("status инициации = %v", body["status"])
	}
	initiatedAt := readTime(t, body, "initiated_at")
	expiresAt := readTime(t, body, "expires_at")
	if expiresAt.Sub(initiatedAt) != 24*time.Hour {
		t.Fatalf("срок передачи = %s, ожидалось ровно 24 часа", expiresAt.Sub(initiatedAt))
	}
	if initiatedAt.Before(started.Add(-time.Minute)) || initiatedAt.After(started.Add(time.Minute)) {
		t.Fatalf("initiated_at = %s вне окна часов окружения %s", initiatedAt, started)
	}

	transfer := env.latestTransfer(t)
	if transfer.State != "pending" {
		t.Fatalf("состояние передачи = %q, ожидалось pending", transfer.State)
	}
	if transfer.FromMembershipID != state.OwnerMember || transfer.ToMembershipID != state.MemberMember {
		t.Fatalf("стороны передачи = %s -> %s, ожидались владелец -> участник",
			transfer.FromMembershipID, transfer.ToMembershipID)
	}
	if !transfer.InitiatedAt.Equal(initiatedAt) || !transfer.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("время передачи в БД (%s, %s) не совпадает с ответом (%s, %s)",
			transfer.InitiatedAt, transfer.ExpiresAt, initiatedAt, expiresAt)
	}
	if invited := env.invitationState(t, invitationID); invited != "revoked" {
		t.Fatalf("приглашение не отозвано инициацией: state=%q", invited)
	}
	var revokedAt *time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT revoked_at FROM invitations WHERE id = $1`, invitationID).Scan(&revokedAt); err != nil {
		t.Fatalf("не удалось прочитать revoked_at: %v", err)
	}
	if revokedAt == nil {
		t.Fatal("отзыв приглашения не зафиксировал revoked_at")
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("до подтверждения владелец = %s, ожидался %s", owner, state.OwnerMember)
	}
	if items := env.notificationsOf(t, state.MemberAccount); len(items) != 1 ||
		items[0]["kind"] != "ownership_transfer_requested" {
		t.Fatalf("участник не получил приглашение к передаче: %v", items)
	}

	// Повторная инициация и попытка участника инициировать передачу отклоняются.
	repeated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if repeated.Status != http.StatusConflict {
		t.Fatalf("повторная инициация вернула %d, ожидался 409: %s", repeated.Status, repeated.string(t))
	}
	if code := repeated.json(t)["code"]; code != "ownership_transfer_pending" {
		t.Fatalf("код повторной инициации = %v", code)
	}
	byMember := env.initiateTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if byMember.Status != http.StatusForbidden {
		t.Fatalf("участник инициировал передачу: %d %s", byMember.Status, byMember.string(t))
	}

	// Неверный пароль не меняет состояние.
	wrong := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, "неверный пароль")
	if wrong.Status != http.StatusUnauthorized {
		t.Fatalf("неверный пароль вернул %d, ожидался 401: %s", wrong.Status, wrong.string(t))
	}
	if code := wrong.json(t)["code"]; code != "invalid_credentials" {
		t.Fatalf("код неверного пароля = %v", code)
	}
	if count := env.transferCount(t, "pending"); count != 1 {
		t.Fatalf("после неудачных попыток pending-передач %d, ожидалась 1", count)
	}
	if state := env.invitationState(t, invitationID); state != "revoked" {
		t.Fatalf("приглашение после инициации = %q, ожидалось revoked", state)
	}

	ownerSessions := env.activeSessionsFor(t, state.OwnerAccount)
	memberSessions := env.activeSessionsFor(t, state.MemberAccount)
	if ownerSessions == 0 || memberSessions == 0 {
		t.Fatalf("сессии до подтверждения: владелец %d, участник %d", ownerSessions, memberSessions)
	}

	// Незавершённая передача временно запрещает изменение состава.
	blockedLeave := env.leaveAs(t, state.MemberClient, state.MemberCSRF)
	if blockedLeave.Status != http.StatusConflict ||
		blockedLeave.json(t)["code"] != "ownership_transfer_pending" {
		t.Fatalf("выход при передаче: %d %s", blockedLeave.Status, blockedLeave.string(t))
	}
	blockedRemove := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if blockedRemove.Status != http.StatusConflict ||
		blockedRemove.json(t)["code"] != "ownership_transfer_pending" {
		t.Fatalf("исключение при передаче: %d %s", blockedRemove.Status, blockedRemove.string(t))
	}
	if membership := env.readMembership(t, state.MemberMember); membership.State != "active" {
		t.Fatalf("заблокированное изменение состава завершило членство: %q", membership.State)
	}

	// Подтверждение владельцем невозможно: подтверждает только цель.
	ownerConfirm := env.confirmTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if ownerConfirm.Status != http.StatusForbidden {
		t.Fatalf("владелец подтвердил передачу: %d %s", ownerConfirm.Status, ownerConfirm.string(t))
	}

	confirmed := env.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if confirmed.Status != http.StatusOK {
		t.Fatalf("подтверждение вернуло %d: %s", confirmed.Status, confirmed.string(t))
	}
	if cache := confirmed.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control подтверждения = %q", cache)
	}
	confirmedBody := confirmed.json(t)
	if confirmedBody["status"] != "ownership_transfer_confirmed" {
		t.Fatalf("status подтверждения = %v", confirmedBody["status"])
	}
	if confirmedBody["reauthentication_required"] != true {
		t.Fatalf("подтверждение не требует повторного входа: %v", confirmedBody)
	}
	if cookie := responseCookie(t, confirmed, session.CookieName); cookie != "" {
		t.Fatalf("подтверждение не очистило cookie сессии: %q", cookie)
	}
	assertNoSensitiveValues(t, "ответ подтверждения", confirmed.string(t),
		setupTestPassword, participantPassword)

	// Роли сменились атомарно, передача закрыта, сессии обоих отозваны.
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.MemberMember {
		t.Fatalf("после подтверждения владелец = %s, ожидался %s", owner, state.MemberMember)
	}
	after := env.latestTransfer(t)
	if after.State != "confirmed" || after.ConfirmedAt == nil {
		t.Fatalf("передача после подтверждения: state=%q confirmed_at=%v", after.State, after.ConfirmedAt)
	}
	if count := env.transferCount(t, "pending"); count != 0 {
		t.Fatalf("после подтверждения осталось %d pending-передач", count)
	}
	if active := env.activeSessionsFor(t, state.OwnerAccount); active != 0 {
		t.Fatalf("у прежнего владельца осталось %d активных сессий", active)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active != 0 {
		t.Fatalf("у нового владельца осталось %d активных сессий", active)
	}
	for _, accountID := range []string{state.OwnerAccount, state.MemberAccount} {
		reasons := env.sessionRevocationReasons(t, accountID)
		found := false
		for _, reason := range reasons {
			if reason == session.RevokedOwnershipTransfer {
				found = true
			}
		}
		if !found {
			t.Fatalf("сессии %s не отозваны по причине ownership_transfer: %v", accountID, reasons)
		}
	}
	if stale := env.meAs(t, state.MemberClient); stale.Status != http.StatusUnauthorized {
		t.Fatalf("старая сессия нового владельца вернула %d, ожидался 401", stale.Status)
	}

	// Уведомления обеим сторонам с новой ролью.
	newOwnerNotifications := env.notificationsOf(t, state.MemberAccount)
	if !hasNotification(newOwnerNotifications, "ownership_transfer_confirmed", "role", "owner") {
		t.Fatalf("новый владелец не получил подтверждение: %v", newOwnerNotifications)
	}
	oldOwnerNotifications := env.notificationsOf(t, state.OwnerAccount)
	if !hasNotification(oldOwnerNotifications, "ownership_transfer_confirmed", "role", "member") {
		t.Fatalf("прежний владелец не получил подтверждение: %v", oldOwnerNotifications)
	}

	// Обе стороны входят заново; роль читается из PostgreSQL.
	ownerClient := env.newClient(t)
	env.loginOwner(t, ownerClient, setupTestPassword)
	me := env.meAs(t, ownerClient)
	if me.Status != http.StatusOK {
		t.Fatalf("GET /v1/me прежнего владельца вернул %d: %s", me.Status, me.string(t))
	}
	membership, _ := me.json(t)["membership"].(map[string]any)
	if membership["role"] != "member" {
		t.Fatalf("роль прежнего владельца = %v, ожидалась member", membership["role"])
	}

	memberClient := env.newClient(t)
	memberCSRF := env.loginParticipant(t, memberClient)
	me = env.meAs(t, memberClient)
	membership, _ = me.json(t)["membership"].(map[string]any)
	if membership["role"] != "owner" {
		t.Fatalf("роль нового владельца = %v, ожидалась owner", membership["role"])
	}

	// Новый владелец действительно распоряжается составом: исключает прежнего.
	removed := env.removeMemberAs(t, memberClient, memberCSRF, state.OwnerMember)
	if removed.Status != http.StatusOK {
		t.Fatalf("новый владелец не исключил участника: %d %s", removed.Status, removed.string(t))
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.MemberMember {
		t.Fatalf("после исключения владелец изменился на %s", owner)
	}
	if active := env.readMembership(t, state.OwnerMember); active.State != "ended" {
		t.Fatalf("членство прежнего владельца = %q, ожидалось ended", active.State)
	}
	// Повторное подтверждение уже закрытой передачи отклоняется.
	again := env.confirmTransferAs(t, memberClient, memberCSRF, participantPassword)
	if again.Status != http.StatusConflict {
		t.Fatalf("повторное подтверждение закрытой передачи вернуло %d: %s",
			again.Status, again.string(t))
	}
	if code := again.json(t)["code"]; code != "ownership_transfer_not_pending" {
		t.Fatalf("код повторного подтверждения = %v", code)
	}
}

// TestOwnershipTransferExpiryKeepsRoles проверяет 6.3: через 24 часа
// подтверждение отклоняется, передача становится expired, роли не меняются.
func TestOwnershipTransferExpiryKeepsRoles(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	env.clock.Advance(24*time.Hour + time.Minute)

	expired := env.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if expired.Status != http.StatusConflict {
		t.Fatalf("просроченное подтверждение вернуло %d, ожидался 409: %s",
			expired.Status, expired.string(t))
	}
	if code := expired.json(t)["code"]; code != "ownership_transfer_expired" {
		t.Fatalf("код просрочки = %v", code)
	}
	transfer := env.latestTransfer(t)
	if transfer.State != "expired" || transfer.ConfirmedAt != nil {
		t.Fatalf("передача после просрочки: state=%q confirmed_at=%v", transfer.State, transfer.ConfirmedAt)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("просрочка изменила владельца на %s", owner)
	}
	if items := env.notificationsOf(t, state.MemberAccount); !hasNotification(items,
		"ownership_transfer_expired", "reason", "expired") {
		t.Fatalf("участник не получил уведомление о просрочке: %v", items)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active == 0 {
		t.Fatal("просрочка отозвала сессию участника")
	}

	// Просроченная передача не блокирует новую инициацию.
	next := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if next.Status != http.StatusOK {
		t.Fatalf("новая инициация после просрочки вернула %d: %s", next.Status, next.string(t))
	}
	if expires := env.latestTransfer(t).ExpiresAt; !expires.After(time.Now()) {
		t.Fatalf("срок новой передачи = %s, ожидался в будущем", expires)
	}
}

// TestExpiredPendingTransferAllowsInitiationWithoutCancel проверяет высокий
// риск ревью: повторная инициация сразу после истечения срока, без отдельного
// confirm/cancel, не конфликтует с частичным уникальным индексом.
func TestExpiredPendingTransferAllowsInitiationWithoutCancel(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	first := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if first.Status != http.StatusOK {
		t.Fatalf("первая инициация вернула %d: %s", first.Status, first.string(t))
	}

	env.clock.Advance(24*time.Hour + time.Minute)

	second := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if second.Status != http.StatusOK {
		t.Fatalf("инициация после просрочки без отмены вернула %d: %s",
			second.Status, second.string(t))
	}
	if count := env.transferCount(t, "pending"); count != 1 {
		t.Fatalf("pending-передач %d, ожидалась ровно одна", count)
	}
	if count := env.transferCount(t, "expired"); count != 1 {
		t.Fatalf("просроченных передач %d, ожидалась одна", count)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("новая инициация изменила владельца на %s", owner)
	}
	if items := env.notificationsOf(t, state.MemberAccount); !hasNotification(items,
		"ownership_transfer_expired", "reason", "expired") {
		t.Fatalf("участник не получил уведомление о просрочке: %v", items)
	}
}

// TestOwnershipTransferRequiresSecondMemberAndActiveSpace проверяет границы:
// передавать некому и передача запрещена вне active.
func TestOwnershipTransferRequiresSecondMemberAndActiveSpace(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)

	alone := env.initiateTransferAs(t, env.client, ownerCSRF, setupTestPassword)
	if alone.Status != http.StatusConflict {
		t.Fatalf("передача без второго участника вернула %d, ожидался 409: %s",
			alone.Status, alone.string(t))
	}
	if code := alone.json(t)["code"]; code != "ownership_transfer_unavailable" {
		t.Fatalf("код отсутствия цели = %v", code)
	}
	if count := env.count(t, "ownership_transfers"); count != 0 {
		t.Fatalf("неудачная инициация создала %d передач", count)
	}

	second := newSetupEnvironment(t)
	state := second.setupTwoMembers(t)
	started := second.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if started.Status != http.StatusOK {
		t.Fatalf("инициация перед неактивностью вернула %d: %s", started.Status, started.string(t))
	}
	if _, err := second.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET state = 'pending_deletion', deletion_started_at = now(),
		purge_not_before = now() + interval '720 hours' WHERE id = $1`, state.SpaceID); err != nil {
		t.Fatalf("не удалось перевести пространство в pending_deletion: %v", err)
	}

	cases := []struct {
		label  string
		call   func() setupResponse
		status int
		code   string
	}{
		{"инициация", func() setupResponse {
			return second.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
		}, http.StatusConflict, "space_inactive"},
		{"подтверждение", func() setupResponse {
			return second.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
		}, http.StatusConflict, "space_inactive"},
		{"отмена", func() setupResponse {
			return second.cancelTransferAs(t, state.OwnerClient, state.OwnerCSRF)
		}, http.StatusConflict, "space_inactive"},
		{"выход", func() setupResponse {
			return second.leaveAs(t, state.MemberClient, state.MemberCSRF)
		}, http.StatusConflict, "space_inactive"},
		{"исключение", func() setupResponse {
			return second.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
		}, http.StatusConflict, "space_inactive"},
	}
	for _, test := range cases {
		response := test.call()
		if response.Status != test.status {
			t.Fatalf("%s в неактивном пространстве вернул %d, ожидался %d: %s",
				test.label, response.Status, test.status, response.string(t))
		}
		if code := response.json(t)["code"]; code != test.code {
			t.Fatalf("%s: код %v, ожидался %s", test.label, code, test.code)
		}
	}
	if owner := second.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("неактивность изменила владельца на %s", owner)
	}
}

// TestOwnershipRoutesSecurityBoundaries проверяет общую границу изменяющих
// маршрутов: Host/Origin, JSON, серверная сессия и CSRF сессии.
func TestOwnershipRoutesSecurityBoundaries(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	post := func(client *http.Client, path, body string, mutate func(*http.Request)) setupResponse {
		request, err := http.NewRequest(http.MethodPost, env.server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("запрос не создан: %v", err)
		}
		request.Header.Set("Origin", setupTestOrigin)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(session.CSRFHeader, state.OwnerCSRF)
		if mutate != nil {
			mutate(request)
		}
		return env.do(t, client, request)
	}
	payload := `{"current_password":"` + setupTestPassword + `"}`

	noOrigin := post(state.OwnerClient, "/v1/ownership-transfer", payload, func(r *http.Request) {
		r.Header.Del("Origin")
	})
	if noOrigin.Status != http.StatusForbidden || noOrigin.json(t)["code"] != "origin_not_allowed" {
		t.Fatalf("без Origin: %d %s", noOrigin.Status, noOrigin.string(t))
	}

	wrongType := post(state.OwnerClient, "/v1/ownership-transfer", payload, func(r *http.Request) {
		r.Header.Set("Content-Type", "text/plain")
	})
	if wrongType.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain вернул %d, ожидался 415", wrongType.Status)
	}

	noCSRF := post(state.OwnerClient, "/v1/ownership-transfer", payload, func(r *http.Request) {
		r.Header.Del(session.CSRFHeader)
	})
	if noCSRF.Status != http.StatusForbidden {
		t.Fatalf("без CSRF вернул %d, ожидался 403", noCSRF.Status)
	}

	unknownField := post(state.OwnerClient, "/v1/ownership-transfer",
		`{"current_password":"x","target":"member"}`, nil)
	if unknownField.Status != http.StatusBadRequest {
		t.Fatalf("неизвестное поле вернуло %d, ожидался 400: %s",
			unknownField.Status, unknownField.string(t))
	}

	anonymousClient := env.newClient(t)
	anonymous := post(anonymousClient, "/v1/ownership-transfer", payload, nil)
	if anonymous.Status != http.StatusUnauthorized {
		t.Fatalf("запрос без сессии вернул %d, ожидался 401", anonymous.Status)
	}

	// CSRF другой сессии не принимается.
	otherClient := env.newClient(t)
	otherCSRF := env.loginOwner(t, otherClient, setupTestPassword)
	foreignCSRF := post(otherClient, "/v1/ownership-transfer", payload, func(r *http.Request) {
		r.Header.Set(session.CSRFHeader, otherCSRF)
	})
	if foreignCSRF.Status != http.StatusOK {
		// Собственный CSRF этой сессии допустим; чужая пара проверяется ниже.
		t.Fatalf("запрос с CSRF своей сессии вернул %d: %s", foreignCSRF.Status, foreignCSRF.string(t))
	}
	mismatch := post(otherClient, "/v1/ownership-transfer", payload, func(r *http.Request) {
		r.Header.Set(session.CSRFHeader, state.MemberCSRF)
	})
	if mismatch.Status != http.StatusForbidden {
		t.Fatalf("CSRF чужой сессии вернул %d, ожидался 403", mismatch.Status)
	}

	// Ответы не содержат пароль, логин и токены.
	for _, response := range []setupResponse{noOrigin, wrongType, noCSRF, unknownField, anonymous} {
		assertNoSensitiveValues(t, "ответ границы владения", response.string(t),
			setupTestPassword, participantPassword, state.OwnerCSRF, state.MemberCSRF)
	}
	assertNoSensitiveValues(t, "журнал границы владения", env.logs.String(),
		setupTestPassword, participantPassword, state.OwnerCSRF, state.MemberCSRF)
}

// hasNotification проверяет наличие уведомления с типом и скалярным полем.
func hasNotification(items []map[string]any, kind, key, value string) bool {
	for _, item := range items {
		if item["kind"] == kind && item[key] == value {
			return true
		}
	}
	return false
}
