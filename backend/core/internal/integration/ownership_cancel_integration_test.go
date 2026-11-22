//go:build integration

package integration

import (
	"net/http"
	"testing"
	"time"
)

// TestOwnershipTransferCancelAndDecline проверяет 6.3: отмена владельцем и
// отклонение участником не меняют роли, идемпотентны и разблокируют состав.
func TestOwnershipTransferCancelAndDecline(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiate := func() {
		t.Helper()
		response := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
		if response.Status != http.StatusOK {
			t.Fatalf("инициация вернула %d: %s", response.Status, response.string(t))
		}
	}
	rolesUnchanged := func() {
		t.Helper()
		if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
			t.Fatalf("отмена изменила владельца на %s", owner)
		}
		if membership := env.readMembership(t, state.OwnerMember); membership.State != "active" {
			t.Fatalf("членство владельца = %q после отмены", membership.State)
		}
		if membership := env.readMembership(t, state.MemberMember); membership.State != "active" {
			t.Fatalf("членство участника = %q после отмены", membership.State)
		}
		if account := env.readAccount(t, state.OwnerAccount); account.State != "active" {
			t.Fatalf("аккаунт владельца = %q после отмены", account.State)
		}
		if account := env.readAccount(t, state.MemberAccount); account.State != "active" {
			t.Fatalf("аккаунт участника = %q после отмены", account.State)
		}
	}

	// Участник отклоняет передачу.
	initiate()
	declined := env.cancelTransferAs(t, state.MemberClient, state.MemberCSRF)
	if declined.Status != http.StatusOK {
		t.Fatalf("отклонение вернуло %d: %s", declined.Status, declined.string(t))
	}
	if status := declined.json(t)["status"]; status != "ownership_transfer_cancelled" {
		t.Fatalf("status отклонения = %v", status)
	}
	if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
		t.Fatalf("передача после отклонения = %q", transfer.State)
	}
	rolesUnchanged()
	if items := env.notificationsOf(t, state.OwnerAccount); !hasNotification(items,
		"ownership_transfer_cancelled", "reason", "cancelled") {
		t.Fatalf("владелец не уведомлён об отклонении: %v", items)
	}

	// Повторная отмена идемпотентна.
	repeated := env.cancelTransferAs(t, state.MemberClient, state.MemberCSRF)
	if repeated.Status != http.StatusOK {
		t.Fatalf("повторная отмена вернула %d: %s", repeated.Status, repeated.string(t))
	}
	if status := repeated.json(t)["status"]; status != "no_pending_ownership_transfer" {
		t.Fatalf("status повторной отмены = %v", status)
	}

	// Владелец отменяет собственную передачу; уведомляется участник.
	initiate()
	cancelled := env.cancelTransferAs(t, state.OwnerClient, state.OwnerCSRF)
	if cancelled.Status != http.StatusOK {
		t.Fatalf("отмена владельцем вернула %d: %s", cancelled.Status, cancelled.string(t))
	}
	if status := cancelled.json(t)["status"]; status != "ownership_transfer_cancelled" {
		t.Fatalf("status отмены = %v", status)
	}
	rolesUnchanged()
	if items := env.notificationsOf(t, state.MemberAccount); !hasNotification(items,
		"ownership_transfer_cancelled", "reason", "cancelled") {
		t.Fatalf("участник не уведомлён об отмене: %v", items)
	}

	// Состав снова доступен: после отмены участник может выйти, а блокировка
	// незавершённой передачи больше не действует.
	left := env.leaveAs(t, state.MemberClient, state.MemberCSRF)
	if left.Status != http.StatusOK {
		t.Fatalf("выход после отмены вернул %d: %s", left.Status, left.string(t))
	}
}

// TestOwnershipTransferCancelAfterExpiry проверяет 6.3: отмена просроченной
// передачи фиксирует expired и не меняет роли.
func TestOwnershipTransferCancelAfterExpiry(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	response := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", response.Status, response.string(t))
	}
	env.clock.Advance(25 * time.Hour)

	expired := env.cancelTransferAs(t, state.MemberClient, state.MemberCSRF)
	if expired.Status != http.StatusOK {
		t.Fatalf("отмена просроченной передачи вернула %d: %s",
			expired.Status, expired.string(t))
	}
	if status := expired.json(t)["status"]; status != "ownership_transfer_expired" {
		t.Fatalf("status просроченной отмены = %v", status)
	}
	if transfer := env.latestTransfer(t); transfer.State != "expired" {
		t.Fatalf("передача = %q, ожидалось expired", transfer.State)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("просроченная отмена изменила владельца на %s", owner)
	}
}

// TestPasswordChangeCancelsTransfer проверяет 6.3: смена пароля любой стороной
// отменяет передачу в той же транзакции.
func TestPasswordChangeCancelsTransfer(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	const nextPassword = "новый пароль участника семьи"
	changed := env.changePasswordAs(t, state.MemberClient, state.MemberCSRF,
		participantPassword, nextPassword)
	if changed.Status != http.StatusOK {
		t.Fatalf("смена пароля вернула %d: %s", changed.Status, changed.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
		t.Fatalf("передача после смены пароля = %q, ожидалось cancelled", transfer.State)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("смена пароля изменила владельца на %s", owner)
	}
	if items := env.notificationsOf(t, state.OwnerAccount); !hasNotification(items,
		"ownership_transfer_cancelled", "reason", "password_change") {
		t.Fatalf("владелец не уведомлён об отмене сменой пароля: %v", items)
	}
	var auditReason string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT metadata->>'reason'
		FROM audit_events
		WHERE event = 'ownership_transfer_cancelled'
		ORDER BY at DESC
		LIMIT 1`).Scan(&auditReason); err != nil {
		t.Fatalf("не удалось прочитать аудит отмены: %v", err)
	}
	if auditReason != "password_change" {
		t.Fatalf("причина в аудите = %q", auditReason)
	}
}

// TestOwnerPasswordChangeCancelsTransfer проверяет 6.3 для второй стороны:
// смена пароля владельцем отменяет передачу, участник получает уведомление, а
// старый пароль перестаёт действовать.
func TestOwnerPasswordChangeCancelsTransfer(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	const nextPassword = "новый пароль владельца семьи"
	changed := env.changePasswordAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword, nextPassword)
	if changed.Status != http.StatusOK {
		t.Fatalf("смена пароля владельца вернула %d: %s", changed.Status, changed.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
		t.Fatalf("передача после смены пароля владельца = %q, ожидалось cancelled", transfer.State)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("смена пароля владельца изменила владельца на %s", owner)
	}
	if items := env.notificationsOf(t, state.MemberAccount); !hasNotification(items,
		"ownership_transfer_cancelled", "reason", "password_change") {
		t.Fatalf("участник не уведомлён об отмене сменой пароля владельца: %v", items)
	}

	oldLogin := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword)
	if oldLogin.Status != http.StatusUnauthorized {
		t.Fatalf("вход со старым паролем вернул %d, ожидался 401", oldLogin.Status)
	}
	newLogin := env.login(t, env.newClient(t), setupTestLogin, nextPassword)
	if newLogin.Status != http.StatusOK {
		t.Fatalf("вход с новым паролем вернул %d: %s", newLogin.Status, newLogin.string(t))
	}
}

// TestMemberRecoveryCodeCancelsTransfer проверяет 6.3 для второй стороны:
// резервный код участника отменяет передачу и уведомляет владельца.
func TestMemberRecoveryCodeCancelsTransfer(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	reissued := env.reissueCodes(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if reissued.Status != http.StatusOK {
		t.Fatalf("перевыпуск кодов участника вернул %d: %s", reissued.Status, reissued.string(t))
	}
	codes := setupCodes(t, reissued)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	verified := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verified.Status != http.StatusOK {
		t.Fatalf("проверка кода участника вернула %d: %s", verified.Status, verified.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
		t.Fatalf("передача после кода участника = %q, ожидалось cancelled", transfer.State)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("код участника изменил владельца на %s", owner)
	}
	if items := env.notificationsOf(t, state.OwnerAccount); !hasNotification(items,
		"ownership_transfer_cancelled", "reason", "recovery_code") {
		t.Fatalf("владелец не уведомлён об отмене кодом участника: %v", items)
	}
}

// TestRecoveryCodeCancelsTransfer проверяет 6.3: использование резервного кода
// отменяет передачу до выдачи новой сессии.
func TestRecoveryCodeCancelsTransfer(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)
	ownerCSRF, _ := setupResponse.json(t)["csrf_token"].(string)
	if ownerCSRF == "" {
		t.Fatalf("настройка не выдала CSRF: %s", setupResponse.string(t))
	}
	env.ownerCSRF = ownerCSRF

	// Второй участник активируется обычным путём, без повторной настройки.
	token, _, _ := env.createInvitation(t, ownerCSRF)
	memberClient := env.newClient(t)
	preAuth := env.fetchAuthCSRF(t, memberClient)
	activated := env.activateInvitationAs(t, memberClient, preAuth, token,
		participantLogin, participantName, participantPassword)
	if activated.Status != http.StatusCreated {
		t.Fatalf("активация вернула %d: %s", activated.Status, activated.string(t))
	}
	memberCSRF, _ := activated.json(t)["csrf_token"].(string)

	owner := env.readOwner(t)
	var memberAccountID, memberMembershipID string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT a.id::text, m.id::text
		FROM memberships m JOIN accounts a ON a.id = m.account_id
		WHERE a.login = $1`, participantLogin).Scan(&memberAccountID, &memberMembershipID); err != nil {
		t.Fatalf("не удалось прочитать участника: %v", err)
	}
	state := twoMemberState{
		SpaceID:       owner.SpaceID,
		OwnerClient:   env.client,
		OwnerCSRF:     ownerCSRF,
		OwnerAccount:  owner.AccountID,
		OwnerMember:   owner.MembershipID,
		MemberClient:  memberClient,
		MemberCSRF:    memberCSRF,
		MemberAccount: memberAccountID,
		MemberMember:  memberMembershipID,
	}

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	verified := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verified.Status != http.StatusOK {
		t.Fatalf("проверка кода вернула %d: %s", verified.Status, verified.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
		t.Fatalf("передача после кода = %q, ожидалось cancelled", transfer.State)
	}
	if ownerNow := env.spaceOwnerMembership(t, state.SpaceID); ownerNow != state.OwnerMember {
		t.Fatalf("код изменил владельца на %s", ownerNow)
	}
	if items := env.notificationsOf(t, state.MemberAccount); !hasNotification(items,
		"ownership_transfer_cancelled", "reason", "recovery_code") {
		t.Fatalf("участник не уведомлён об отмене кодом: %v", items)
	}
}
