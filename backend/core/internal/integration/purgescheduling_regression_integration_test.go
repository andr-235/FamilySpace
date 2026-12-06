//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// holdPassLock удерживает первый общий advisory-ключ очистки отдельной
// тестовой сессией. Возвращённая функция освобождает ключ и подтверждает
// освобождение пробным захватом; при падении теста до вызова ключ снимает
// закрытие сессии в cleanup connect.
func holdPassLock(t *testing.T, env *setupEnvironment) func() {
	t.Helper()
	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, spacedeletion.PurgeLockKey)

	released := false
	t.Cleanup(func() {
		if released {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := holder.Close(ctx); err != nil {
			t.Logf("закрытие удерживающего соединения: %v", err)
		}
	})

	return func() {
		advisoryUnlock(t, holder, spacedeletion.PurgeLockKey)
		released = true

		probe := connect(t, env.schema.dsn)
		if !advisoryTryLock(t, probe, spacedeletion.PurgeLockKey) {
			t.Fatal("ключ очистки удерживается после подтверждённого освобождения")
		}
		advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	}
}

// TestAccountPurgeSkippedByBusyLockStillReachesPurged детерминированно
// воспроизводит причину FAIL Heavy checks #4: занятость общего advisory-ключа
// штатно пропускает очистку аккаунтов, а проход только очистки пространства не
// устраняет завершённое членство со сроком очистки в будущем.
func TestAccountPurgeSkippedByBusyLockStillReachesPurged(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления пространства вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	// Занятый ключ гарантирует штатный пропуск очистки аккаунтов независимо от
	// порядка планирования горутин.
	release := holdPassLock(t, env)
	purged, err := env.processDueAccounts(t)
	if err != nil {
		t.Fatalf("проход при занятом общем ключе завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("пропущенный проход очистил %d аккаунтов, ожидалось 0", purged)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт очищен при занятом общем ключе")
	}
	account := env.readAccount(t, state.MemberAccount)
	membership := env.readMembership(t, state.MemberMember)
	if account.State != "pending_deletion" {
		t.Fatalf("состояние аккаунта %q, ожидалось pending_deletion", account.State)
	}
	if membership.State != "ended" {
		t.Fatalf("состояние членства %q, ожидалось ended", membership.State)
	}
	if membership.PurgeDueAt == nil || !membership.PurgeDueAt.After(env.clock.Now()) {
		t.Fatalf("срок членства %v, ожидался в будущем", membership.PurgeDueAt)
	}
	release()

	// Один проход только очистки пространства не устраняет причину: срок
	// членства ещё не наступил, пространство остаётся pending_deletion.
	purged, err = env.processDue(t)
	if err != nil {
		t.Fatalf("проход пространства до очистки аккаунта завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("проход пространства до очистки аккаунта очистил %d пространств", purged)
	}
	space := env.readSpaceDeletionByID(t, state.SpaceID)
	if space.State != "pending_deletion" {
		t.Fatalf("состояние пространства %q, ожидалось pending_deletion", space.State)
	}
	if space.PurgeStartedAt != nil {
		t.Fatal("очистка пространства началась до наступления срока членства")
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт очищен проходом пространства")
	}

	// Очистка аккаунта снимает завершённое членство, после чего проход
	// пространства достигает purged.
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("очищено аккаунтов %d, ожидался 1", got)
	}
	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт остался после очистки")
	}
	if got := env.countRowsWhere(t, "memberships", "account_id = $1", state.MemberAccount); got != 0 {
		t.Fatalf("членств аккаунта: %d, ожидалось 0", got)
	}
	if got := env.mustProcessDue(t); got != 1 {
		t.Fatalf("очищено пространств %d, ожидалось 1", got)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", got)
	}
	if got := env.countByTable(t, "accounts"); got != 0 {
		t.Fatalf("аккаунтов после очистки: %d, ожидалось 0", got)
	}
	if got := env.countByTable(t, "memberships"); got != 0 {
		t.Fatalf("членств после очистки: %d, ожидалось 0", got)
	}
}
