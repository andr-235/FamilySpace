//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/andr-235/familyspace/core/internal/recovery"
)

// TestInvitationActivationRollsBackWhenRecoveryCodesFail проверяет откат всей
// транзакции активации при отказе сохранения резервных кодов: аккаунт,
// членство и приглашение не меняются, частичного состояния не остаётся.
func TestInvitationActivationRollsBackWhenRecoveryCodesFail(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)

	env.installFailTrigger(t, "fail_recovery_codes_insert", "recovery_codes", "BEFORE INSERT", "")
	failed := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if failed.Status != http.StatusServiceUnavailable {
		t.Fatalf("активация при отказе кодов вернула %d: %s",
			failed.Status, failed.string(t))
	}
	assertActivationRolledBack(t, env, token, 1, 1)
	var participantAccount string
	err := env.schema.conn.QueryRow(testContext(t), `
		SELECT id::text FROM accounts WHERE login = $1`, participantLogin).Scan(&participantAccount)
	if err == nil {
		t.Fatal("после отката остался аккаунт участника")
	}
	env.dropFailTrigger(t, "fail_recovery_codes_insert", "recovery_codes")

	// Тот же токен активируется после снятия инъекции: транзакция не оставила
	// частично созданного аккаунта.
	ok := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if ok.Status != http.StatusCreated {
		t.Fatalf("активация после отката вернула %d: %s", ok.Status, ok.string(t))
	}
	codes := recoveryCodesFromActivation(t, ok)
	if len(codes) != recovery.CodeCount {
		t.Fatalf("после успешной активации %d кодов", len(codes))
	}
	if count := env.count(t, "accounts"); count != 2 {
		t.Fatalf("аккаунтов = %d, ожидалось 2", count)
	}
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT id::text FROM accounts WHERE login = $1`, participantLogin).Scan(&participantAccount); err != nil {
		t.Fatalf("аккаунт участника не найден: %v", err)
	}
	if codes := env.countRecoveryCodes(t, participantAccount); codes != recovery.CodeCount {
		t.Fatalf("у участника %d кодов, ожидалось %d", codes, recovery.CodeCount)
	}
}

// TestInvitationActivationCodesRecoverAccess проверяет, что выданные при
// активации коды действительно восстанавливают доступ, а не только выглядят
// корректно.
func TestInvitationActivationCodesRecoverAccess(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	activated := env.activateInvitationAs(t, client, csrfToken, token,
		participantLogin, participantName, participantPassword)
	if activated.Status != http.StatusCreated {
		t.Fatalf("активация вернула %d: %s", activated.Status, activated.string(t))
	}
	codes := recoveryCodesFromActivation(t, activated)

	verifyClient := env.newClient(t)
	verifyCSRF := env.fetchAuthCSRF(t, verifyClient)
	verified := env.verifyRecovery(t, verifyClient, verifyCSRF, codes[0])
	if verified.Status != http.StatusOK {
		t.Fatalf("восстановление первым кодом вернуло %d: %s",
			verified.Status, verified.string(t))
	}
	if recoveryCookie(t, verified) == "" {
		t.Fatal("восстановление не выдало grant")
	}

	// Другой код из того же набора остаётся пригодным: набор не был испорчен.
	secondClient := env.newClient(t)
	secondCSRF := env.fetchAuthCSRF(t, secondClient)
	second := env.verifyRecovery(t, secondClient, secondCSRF, codes[1])
	if second.Status != http.StatusOK {
		t.Fatalf("второй код вернул %d: %s", second.Status, second.string(t))
	}
}
