//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/notification"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// TestSpaceDeletionStartReadOnlyAndCancel проверяет задачи 8.1, 8.3 и 8.4 на
// реальном PostgreSQL: запуск владельцем с паролем, отзыв приглашения и
// отмену передачи, read-only в pending_deletion, отмену и повторный запуск.
func TestSpaceDeletionStartReadOnlyAndCancel(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)
	spaceID := state.SpaceID

	// Приглашение и передача существуют до запуска удаления: обе сущности
	// обязаны быть отменены той же транзакцией.
	invitationID := env.insertActiveInvitation(t, spaceID)
	transfer := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if transfer.Status != http.StatusOK {
		t.Fatalf("инициация передачи вернула %d: %s", transfer.Status, transfer.string(t))
	}

	// Участник не владелец: запуск отклоняется до разбора тела.
	response := env.startDeletionAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if response.Status != http.StatusForbidden {
		t.Fatalf("запуск удаления участником вернул %d: %s", response.Status, response.string(t))
	}

	// Неверный пароль владельца не меняет состояние пространства.
	response = env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, "wrong password value")
	if response.Status != http.StatusUnauthorized || deletionErrorCode(t, response) != "invalid_credentials" {
		t.Fatalf("запуск с неверным паролем вернул %d/%q: %s",
			response.Status, deletionErrorCode(t, response), response.string(t))
	}
	if row := env.readSpaceDeletionByID(t, spaceID); row.State != "active" {
		t.Fatalf("пространство после неудачного запуска в состоянии %q", row.State)
	}

	// Успешный запуск.
	response = env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	body := response.json(t)
	if body["status"] != "space_deletion_started" || body["state"] != "pending_deletion" {
		t.Fatalf("ответ запуска удаления: %s", response.string(t))
	}
	startedAt := readTime(t, body, "deletion_started_at")
	notBefore := readTime(t, body, "purge_not_before")
	effective := readTime(t, body, "purge_effective_at")
	if notBefore.Sub(startedAt) != spacedeletion.MinRetention {
		t.Fatalf("purge_not_before - deletion_started_at = %v, ожидалось %v",
			notBefore.Sub(startedAt), spacedeletion.MinRetention)
	}
	if !effective.Equal(notBefore) {
		t.Fatalf("purge_effective_at = %s, ожидался purge_not_before %s", effective, notBefore)
	}

	row := env.readSpaceDeletionByID(t, spaceID)
	if row.State != "pending_deletion" || row.DeletionStartedAt == nil ||
		row.PurgeNotBefore == nil || row.PurgeEffectiveAt == nil {
		t.Fatalf("строка spaces после запуска: %+v", row)
	}
	if row.PurgeNotBefore.Sub(*row.DeletionStartedAt) != spacedeletion.MinRetention {
		t.Fatalf("срок в PostgreSQL = %v", row.PurgeNotBefore.Sub(*row.DeletionStartedAt))
	}

	if got := env.invitationState(t, invitationID); got != "revoked" {
		t.Fatalf("активное приглашение в состоянии %q, ожидалось revoked", got)
	}
	if got := env.latestTransfer(t).State; got != "cancelled" {
		t.Fatalf("передача в состоянии %q, ожидалось cancelled", got)
	}

	// Уведомление получает каждый действующий участник, payload содержит
	// только безопасную плановую дату.
	for _, accountID := range []string{state.OwnerAccount, state.MemberAccount} {
		items := env.notificationsOf(t, accountID)
		found := false
		for _, item := range items {
			if item["kind"] != notification.KindSpaceDeletionStarted {
				continue
			}
			value, _ := item["purge_effective_at"].(string)
			parsed, err := time.Parse(time.RFC3339Nano, value)
			if err != nil || !parsed.Equal(effective) {
				t.Fatalf("payload уведомления %v не содержит плановую дату", item)
			}
			found = true
		}
		if !found {
			t.Fatalf("участник %s не получил уведомление о запуске удаления: %v", accountID, items)
		}
	}
	if count := env.countRowsEvent(t, "space_deletion_started", spaceID); count != 1 {
		t.Fatalf("событий аудита запуска %d, ожидалось 1", count)
	}

	// Состояние читает и участник: приглашение и чужие данные не нужны.
	status := env.deletionStatusAs(t, state.MemberClient)
	if status.Status != http.StatusOK {
		t.Fatalf("GET /v1/space/deletion вернул %d: %s", status.Status, status.string(t))
	}
	if status.json(t)["state"] != "pending_deletion" {
		t.Fatalf("статус удаления: %s", status.string(t))
	}

	// Read-only: состав, приглашения, выход и передача отклоняются сервером.
	mutations := []struct {
		name     string
		response setupResponse
	}{
		{"приглашение", env.createInvitationAs(t, state.OwnerClient, state.OwnerCSRF)},
		{"выход", env.leaveAs(t, state.MemberClient, state.MemberCSRF)},
		{"исключение", env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)},
		{"передача", env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)},
	}
	for _, mutation := range mutations {
		if mutation.response.Status != http.StatusConflict {
			t.Fatalf("%s в pending_deletion вернуло %d: %s",
				mutation.name, mutation.response.Status, mutation.response.string(t))
		}
		if code := deletionErrorCode(t, mutation.response); code != "space_inactive" {
			t.Fatalf("%s в pending_deletion вернуло код %q", mutation.name, code)
		}
	}
	if active := env.countByState(t, "memberships", "active"); active != 2 {
		t.Fatalf("после отказов активных членств %d, ожидалось 2", active)
	}
	if active := env.countByState(t, "accounts", "active"); active != 2 {
		t.Fatalf("после отказов активных аккаунтов %d, ожидалось 2", active)
	}

	// Отмена участником отклоняется, владельцем — возвращает active. Неверный
	// пароль владельца не меняет состояние: подтверждение обязательно.
	response = env.cancelDeletionAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if response.Status != http.StatusForbidden {
		t.Fatalf("отмена удаления участником вернула %d: %s", response.Status, response.string(t))
	}
	response = env.cancelDeletionAs(t, state.OwnerClient, state.OwnerCSRF, "wrong password")
	if response.Status != http.StatusUnauthorized || deletionErrorCode(t, response) != "invalid_credentials" {
		t.Fatalf("отмена с неверным паролем вернула %d/%q: %s",
			response.Status, deletionErrorCode(t, response), response.string(t))
	}
	if got := env.readSpaceDeletionByID(t, spaceID).State; got != "pending_deletion" {
		t.Fatalf("неверный пароль изменил состояние на %q", got)
	}
	response = env.cancelDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("отмена удаления вернула %d: %s", response.Status, response.string(t))
	}
	if body := response.json(t); body["status"] != "space_deletion_cancelled" || body["state"] != "active" {
		t.Fatalf("ответ отмены: %s", response.string(t))
	}
	row = env.readSpaceDeletionByID(t, spaceID)
	if row.State != "active" || row.DeletionStartedAt != nil || row.PurgeNotBefore != nil ||
		row.PurgeEffectiveAt != nil || row.PurgeStartedAt != nil {
		t.Fatalf("строка spaces после отмены: %+v", row)
	}
	if count := env.countRowsEvent(t, "space_deletion_cancelled", spaceID); count != 1 {
		t.Fatalf("событий аудита отмены %d, ожидалось 1", count)
	}

	// После отмены пространство снова изменяемо: передача запускается, а затем
	// отменяется, чтобы повторный запуск удаления прошёл без незавершённой
	// передачи.
	response = env.cancelDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusConflict || deletionErrorCode(t, response) != "deletion_not_pending" {
		t.Fatalf("повторная отмена вернула %d/%q: %s",
			response.Status, deletionErrorCode(t, response), response.string(t))
	}
	if response := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("передача после отмены вернула %d: %s", response.Status, response.string(t))
	}
	if response := env.cancelTransferAs(t, state.OwnerClient, state.OwnerCSRF); response.Status != http.StatusOK {
		t.Fatalf("отмена передачи после отмены удаления вернула %d: %s", response.Status, response.string(t))
	}
	response = env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("повторный запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
}

// TestSpaceDeletionStatusCheckMakesDueTransitionDurable проверяет 8.5:
// проверка срока при запросе GET /v1/space/deletion фиксирует durable-переход
// в purging, не дожидаясь тика планировщика. До срока состояние не меняется, а
// удаление данных остаётся за обычным проходом планировщика.
func TestSpaceDeletionStatusCheckMakesDueTransitionDurable(t *testing.T) {
	t.Run("до срока состояние не меняется", func(t *testing.T) {
		env := newSetupEnvironmentWithExport(t)
		state := env.setupTwoMembers(t)
		if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); response.Status != http.StatusOK {
			t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
		}

		response := env.deletionStatusAs(t, state.OwnerClient)
		if response.Status != http.StatusOK {
			t.Fatalf("GET /v1/space/deletion вернул %d: %s", response.Status, response.string(t))
		}
		if response.json(t)["state"] != "pending_deletion" {
			t.Fatalf("статус до срока: %s", response.string(t))
		}
		if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "pending_deletion" {
			t.Fatalf("состояние до срока %q", got)
		}
		if count := env.countRowsEvent(t, "space_purge_started", state.SpaceID); count != 0 {
			t.Fatalf("до срока зафиксировано событий очистки: %d", count)
		}
	})

	t.Run("после срока запрос фиксирует purging", func(t *testing.T) {
		env := newSetupEnvironmentWithExport(t)
		state := env.setupTwoMembers(t)
		if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); response.Status != http.StatusOK {
			t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
		}
		env.forceDeletionDue(t, state.SpaceID)

		response := env.deletionStatusAs(t, state.OwnerClient)
		if response.Status != http.StatusOK {
			t.Fatalf("GET /v1/space/deletion вернул %d: %s", response.Status, response.string(t))
		}
		body := response.json(t)
		if body["state"] != "purging" {
			t.Fatalf("статус после срока: %s", response.string(t))
		}
		if _, ok := body["purge_started_at"].(string); !ok {
			t.Fatalf("ответ не содержит purge_started_at: %s", response.string(t))
		}

		row := env.readSpaceDeletionByID(t, state.SpaceID)
		if row.State != "purging" || row.PurgeStartedAt == nil {
			t.Fatalf("строка spaces после проверки: %+v", row)
		}
		if count := env.countRowsEvent(t, "space_purge_started", state.SpaceID); count != 1 {
			t.Fatalf("событий начала очистки %d, ожидалось 1", count)
		}
		// Запрос не удаляет данные: строки и S3 остаются до прохода планировщика.
		if count := env.countByTable(t, "accounts"); count != 2 {
			t.Fatalf("проверка при запросе удалила аккаунты: %d", count)
		}

		// В purging сессия ограничена export_only: состояние удаления больше не
		// читается, а очистку завершает планировщик.
		if response := env.deletionStatusAs(t, state.OwnerClient); response.Status != http.StatusForbidden ||
			deletionErrorCode(t, response) != "forbidden" {
			t.Fatalf("GET в purging вернул %d/%q: %s",
				response.Status, deletionErrorCode(t, response), response.string(t))
		}
		if purged := env.mustProcessDue(t); purged != 1 {
			t.Fatalf("планировщик очистил %d пространств, ожидалось 1", purged)
		}
		if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
			t.Fatalf("состояние после планировщика %q", got)
		}
	})

	t.Run("конкурентная проверка переводит один раз", func(t *testing.T) {
		env := newSetupEnvironmentWithExport(t)
		state := env.setupTwoMembers(t)
		if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); response.Status != http.StatusOK {
			t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
		}
		env.forceDeletionDue(t, state.SpaceID)

		const attempts = 4
		var (
			wg       sync.WaitGroup
			mu       sync.Mutex
			started  int
			failures []error
		)
		for attempt := 0; attempt < attempts; attempt++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				transitioned, err := env.deletions.CheckDue(testContext(t), state.SpaceID)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					failures = append(failures, err)
					return
				}
				if transitioned {
					started++
				}
			}()
		}
		wg.Wait()

		if len(failures) > 0 {
			t.Fatalf("конкурентная проверка завершилась ошибкой: %v", failures)
		}
		if started != 1 {
			t.Fatalf("переход в purging выполнен %d раз, ожидался 1", started)
		}
		if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
			t.Fatalf("состояние после конкурентной проверки %q", got)
		}
		if count := env.countRowsEvent(t, "space_purge_started", state.SpaceID); count != 1 {
			t.Fatalf("после конкурентной проверки событий очистки %d, ожидалось 1", count)
		}
	})
}

// TestSpaceDeletionCancelDoesNotRestoreCleanedData проверяет 8.4: отмена
// возвращает active, но очищенный аккаунт, отозванные сессии и отозванное
// приглашение не восстанавливаются.
func TestSpaceDeletionCancelDoesNotRestoreCleanedData(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	// Участник выходит до запуска удаления: аккаунт уходит в pending_deletion,
	// сессия отзывается, членство завершается.
	if response := env.leaveAs(t, state.MemberClient, state.MemberCSRF); response.Status != http.StatusOK {
		t.Fatalf("выход участника вернул %d: %s", response.Status, response.string(t))
	}
	if got := env.readAccount(t, state.MemberAccount).State; got != "pending_deletion" {
		t.Fatalf("аккаунт участника в состоянии %q", got)
	}
	if got := env.readMembership(t, state.MemberMember).State; got != "ended" {
		t.Fatalf("членство участника в состоянии %q", got)
	}

	token, _, _ := env.createInvitation(t, state.OwnerCSRF)
	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	if got := env.invitationState(t, env.invitationByToken(t, token).ID); got != "revoked" {
		t.Fatalf("приглашение в состоянии %q, ожидалось revoked", got)
	}
	if response := env.cancelDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("отмена удаления вернула %d: %s", response.Status, response.string(t))
	}

	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "active" {
		t.Fatalf("пространство после отмены в состоянии %q", got)
	}
	if got := env.readAccount(t, state.MemberAccount).State; got != "pending_deletion" {
		t.Fatalf("отмена восстановила аккаунт участника: состояние %q", got)
	}
	if got := env.readMembership(t, state.MemberMember).State; got != "ended" {
		t.Fatalf("отмена восстановила членство участника: состояние %q", got)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active != 0 {
		t.Fatalf("у очищенного участника %d активных сессий", active)
	}

	// Отозванное приглашение не возвращается в оборот.
	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	response := env.activateInvitationAs(t, client, csrfToken, token, "late-member", "Поздний", participantPassword)
	if response.Status != http.StatusConflict || deletionErrorCode(t, response) != "invitation_invalid" {
		t.Fatalf("активация отозванного приглашения вернула %d/%q: %s",
			response.Status, deletionErrorCode(t, response), response.string(t))
	}
}

// TestSpaceDeletionStartAndPasswordChangeSerialize проверяет 8.1: запуск
// удаления и смена пароля сериализуются на строке аккаунта. Если пароль
// изменился, пока запуск ждал блокировку пространства, повторная сверка хеша
// отклоняет запуск, а пространство остаётся active.
func TestSpaceDeletionStartAndPasswordChangeSerialize(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	ctx := testContext(t)
	conn, err := env.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("не удалось получить соединение: %v", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("не удалось начать транзакцию блокировки: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM spaces WHERE id = $1 FOR NO KEY UPDATE`,
		state.SpaceID).Scan(&lockedID); err != nil {
		t.Fatalf("не удалось заблокировать пространство: %v", err)
	}

	deletePayload, _ := json.Marshal(map[string]string{"current_password": setupTestPassword})
	type callResult struct {
		status int
		body   []byte
		err    error
	}
	started := make(chan callResult, 1)
	go func() {
		status, body, err := invitationCall(state.OwnerClient, http.MethodPost,
			env.server.URL+"/v1/space/deletion", deletePayload, state.OwnerCSRF, "")
		started <- callResult{status: status, body: body, err: err}
	}()
	env.waitForLockedQuery(t, "%FROM spaces%FOR NO KEY UPDATE%")

	// Смена пароля не ждёт строку пространства и успевает, пока запуск
	// удерживается внешней транзакцией.
	changePayload, _ := json.Marshal(map[string]string{
		"current_password": setupTestPassword,
		"new_password":     "новый пароль после гонки",
	})
	if changed := env.postAs(t, state.OwnerClient, "/v1/auth/password",
		string(changePayload), state.OwnerCSRF); changed.Status != http.StatusOK {
		t.Fatalf("смена пароля вернула %d: %s", changed.Status, changed.string(t))
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("не удалось освободить пространство: %v", err)
	}
	start := <-started
	if start.err != nil {
		t.Fatalf("запуск удаления завершился ошибкой: %v", start.err)
	}
	if start.status != http.StatusUnauthorized {
		t.Fatalf("запуск после смены пароля вернул %d: %s", start.status, start.body)
	}
	response := setupResponse{Status: start.status, Body: start.body}
	if code := deletionErrorCode(t, response); code != "invalid_credentials" {
		t.Fatalf("код запуска после смены пароля %q", code)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "active" {
		t.Fatalf("проигравший запуск изменил состояние на %q", got)
	}
}

// TestSpaceDeletionCancelAndPurgeSerializeOnSpaceRow проверяет 8.4/8.5:
// отмена и планировщик берут блокировку строки spaces в режиме FOR NO KEY
// UPDATE. Ожидание на этой блокировке доказывает общий режим: ни отмена, ни
// очистка не обходят строку пространства и не используют FOR UPDATE.
func TestSpaceDeletionCancelAndPurgeSerializeOnSpaceRow(t *testing.T) {
	t.Run("cancel waits for space row", func(t *testing.T) {
		env := newSetupEnvironmentWithExport(t)
		state := env.setupTwoMembers(t)
		if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); response.Status != http.StatusOK {
			t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
		}

		release := env.lockSpaceRow(t, state.SpaceID)
		payload, _ := json.Marshal(map[string]string{"current_password": setupTestPassword})
		type result struct {
			status int
			body   []byte
			err    error
		}
		done := make(chan result, 1)
		go func() {
			status, body, err := invitationCall(state.OwnerClient, http.MethodDelete,
				env.server.URL+"/v1/space/deletion", payload, state.OwnerCSRF, "")
			done <- result{status: status, body: body, err: err}
		}()
		env.waitForLockedQuery(t, "%FROM spaces%FOR NO KEY UPDATE%")
		release()

		outcome := <-done
		if outcome.err != nil {
			t.Fatalf("отмена завершилась ошибкой: %v", outcome.err)
		}
		if outcome.status != http.StatusOK {
			t.Fatalf("отмена вернула %d: %s", outcome.status, outcome.body)
		}
		if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "active" {
			t.Fatalf("состояние после отмены %q", got)
		}
		if purged := env.mustProcessDue(t); purged != 0 {
			t.Fatalf("планировщик очистил активное пространство: %d", purged)
		}
		if count := env.countByTable(t, "accounts"); count != 2 {
			t.Fatalf("отмена потеряла аккаунты: %d", count)
		}
	})

	t.Run("scheduler waits for space row", func(t *testing.T) {
		env := newSetupEnvironmentWithExport(t)
		state := env.setupTwoMembers(t)
		if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); response.Status != http.StatusOK {
			t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
		}
		env.forceDeletionDue(t, state.SpaceID)

		release := env.lockSpaceRow(t, state.SpaceID)
		done := make(chan struct{})
		var (
			purged   int
			purgeErr error
		)
		go func() {
			purged, purgeErr = env.processDue(t)
			close(done)
		}()
		env.waitForLockedQuery(t, "%FROM spaces%FOR NO KEY UPDATE%")
		release()
		<-done

		if purgeErr != nil {
			t.Fatalf("проход планировщика завершился ошибкой: %v", purgeErr)
		}
		if purged != 1 {
			t.Fatalf("очищено пространств %d, ожидалось 1", purged)
		}
		if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
			t.Fatalf("состояние после очистки %q", got)
		}
		if count := env.countByTable(t, "accounts"); count != 0 {
			t.Fatalf("после очистки осталось аккаунтов: %d", count)
		}
	})
}

// TestSpaceDeletionAndTransferConfirmSerialize проверяет сценарий спеки
// «гонка с удалением»: подтверждение передачи и запуск удаления берут одну
// блокировку строки spaces, поэтому успешен ровно один переход, а состояние
// пространства и передачи остаётся согласованным.
func TestSpaceDeletionAndTransferConfirmSerialize(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)
	if response := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("инициация передачи вернула %d: %s", response.Status, response.string(t))
	}

	// Внешняя транзакция держит строку пространства: оба запроса встают в
	// очередь на ту же блокировку, поэтому результат не зависит от планировщика
	// горутин, а порядок разрешения задаёт PostgreSQL.
	release := env.lockSpaceRow(t, state.SpaceID)
	type result struct {
		status int
		body   []byte
		err    error
	}
	confirmBody, _ := json.Marshal(map[string]string{"current_password": participantPassword})
	deleteBody, _ := json.Marshal(map[string]string{"current_password": setupTestPassword})
	confirmed := make(chan result, 1)
	deleted := make(chan result, 1)
	go func() {
		status, body, err := invitationCall(state.MemberClient, http.MethodPost,
			env.server.URL+"/v1/ownership-transfer/confirm", confirmBody, state.MemberCSRF, "")
		confirmed <- result{status: status, body: body, err: err}
	}()
	go func() {
		status, body, err := invitationCall(state.OwnerClient, http.MethodPost,
			env.server.URL+"/v1/space/deletion", deleteBody, state.OwnerCSRF, "")
		deleted <- result{status: status, body: body, err: err}
	}()
	env.waitForLockedQuery(t, "%FROM spaces%FOR NO KEY UPDATE%")
	release()

	confirmResult := <-confirmed
	deletionResult := <-deleted
	if confirmResult.err != nil || deletionResult.err != nil {
		t.Fatalf("запросы завершились ошибкой: %v / %v", confirmResult.err, deletionResult.err)
	}
	confirmOK := confirmResult.status == http.StatusOK
	deleteOK := deletionResult.status == http.StatusOK
	if confirmOK == deleteOK {
		t.Fatalf("ожидался ровно один успех: подтверждение %d, удаление %d",
			confirmResult.status, deletionResult.status)
	}

	row := env.readSpaceDeletionByID(t, state.SpaceID)
	if confirmOK {
		if deletionResult.status != http.StatusForbidden {
			t.Fatalf("запуск удаления после передачи вернул %d: %s",
				deletionResult.status, deletionResult.body)
		}
		if row.State != "active" || row.OwnerMembershipID == nil ||
			*row.OwnerMembershipID != state.MemberMember {
			t.Fatalf("после передачи состояние %q, владелец %v", row.State, row.OwnerMembershipID)
		}
		if got := env.latestTransfer(t).State; got != "confirmed" {
			t.Fatalf("передача в состоянии %q, ожидалось confirmed", got)
		}
	} else {
		if confirmResult.status != http.StatusConflict || deletionErrorCode(t,
			setupResponse{Status: confirmResult.status, Body: confirmResult.body}) != "space_inactive" {
			t.Fatalf("подтверждение передачи после запуска удаления вернуло %d: %s",
				confirmResult.status, confirmResult.body)
		}
		if row.State != "pending_deletion" {
			t.Fatalf("после запуска удаления состояние %q", row.State)
		}
		if got := env.latestTransfer(t).State; got != "cancelled" {
			t.Fatalf("передача в состоянии %q, ожидалось cancelled", got)
		}
	}
	if active := env.countByState(t, "memberships", "active"); active != 2 {
		t.Fatalf("активных членств после гонки %d, ожидалось 2", active)
	}
}

// TestSpaceDeletionEffectiveAtHonorsAuthority проверяет 8.2: плановая дата
// очистки равна max(purge_not_before, последний необходимый authority_end), а
// срок личных данных аккаунта от этого не продлевается. Более позднее окно
// задаётся в изолированной схеме: продуктовая формула должна работать и для
// будущих доменных сроков, а не только для текущих 720 часов.
func TestSpaceDeletionEffectiveAtHonorsAuthority(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	if response := env.leaveAs(t, state.MemberClient, state.MemberCSRF); response.Status != http.StatusOK {
		t.Fatalf("выход участника вернул %d: %s", response.Status, response.string(t))
	}

	later := env.clock.Now().UTC().Add(spacedeletion.MinRetention + 48*time.Hour).Truncate(time.Microsecond)
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE accounts SET purge_due_at = $2 WHERE id = $1`, state.MemberAccount, later); err != nil {
		t.Fatalf("не удалось задать срок аккаунта: %v", err)
	}
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE memberships SET purge_due_at = $2 WHERE id = $1`, state.MemberMember, later); err != nil {
		t.Fatalf("не удалось задать срок членства: %v", err)
	}

	response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	body := response.json(t)
	notBefore := readTime(t, body, "purge_not_before")
	effective := readTime(t, body, "purge_effective_at")
	if !effective.Equal(later) {
		t.Fatalf("purge_effective_at = %s, ожидался срок полномочий %s", effective, later)
	}
	if !later.After(notBefore) {
		t.Fatalf("тестовый срок %s не позже purge_not_before %s", later, notBefore)
	}

	account := env.readAccount(t, state.MemberAccount)
	if account.PurgeDueAt == nil || !account.PurgeDueAt.Equal(later) {
		t.Fatalf("удаление пространства изменило срок аккаунта: %v, ожидался %s",
			account.PurgeDueAt, later)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).PurgeEffectiveAt; got == nil || !got.Equal(later) {
		t.Fatalf("в PostgreSQL purge_effective_at = %v, ожидался %s", got, later)
	}
}

// TestSpaceDeletionEffectiveAtHonorsExportWindow проверяет 8.2: артефакт
// экспорта, созданный до дедлайна, продлевает очистку пространства до своего
// expires_at. Пересчёт под блокировкой при переходе в purging не позволяет
// обойти окно экспорта сдвигом purge_not_before.
func TestSpaceDeletionEffectiveAtHonorsExportWindow(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	if response := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}

	// Артефакт живёт сутки после минимального срока очистки.
	expiresAt := env.clock.Now().UTC().Add(spacedeletion.MinRetention + 24*time.Hour).
		Truncate(time.Microsecond)
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE export_artifacts ea
		SET expires_at = $2
		FROM memberships m
		WHERE m.account_id = ea.account_id AND m.space_id = $1`,
		state.SpaceID, expiresAt); err != nil {
		t.Fatalf("не удалось задать срок артефакта: %v", err)
	}

	response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	if effective := readTime(t, response.json(t), "purge_effective_at"); !effective.Equal(expiresAt) {
		t.Fatalf("purge_effective_at = %s, ожидался срок артефакта %s", effective, expiresAt)
	}

	// Минимальный срок уже в прошлом, но окно экспорта не закрыто: очистка
	// обязана ждать expires_at, а не сохранённый purge_not_before.
	env.forceDeletionDue(t, state.SpaceID)
	if purged := env.mustProcessDue(t); purged != 0 {
		t.Fatalf("очистка обошла окно экспорта: очищено %d", purged)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "pending_deletion" {
		t.Fatalf("состояние до закрытия окна экспорта %q", got)
	}
	if count := env.countByTable(t, "accounts"); count != 2 {
		t.Fatalf("до закрытия окна экспорта аккаунтов %d", count)
	}

	env.forceArtifactExpiry(t, state.SpaceID)
	if purged := env.mustProcessDue(t); purged != 1 {
		t.Fatalf("после закрытия окна очищено %d пространств, ожидалось 1", purged)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
		t.Fatalf("состояние после закрытия окна %q", got)
	}
}

// TestSpacePurgeDeletesDataAndAllowsSetup проверяет 8.5–8.8: durable переход,
// удаление S3 и PostgreSQL, повторную идемпотентную очистку и новый setup.
func TestSpacePurgeDeletesDataAndAllowsSetup(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	// Два артефакта экспорта и один объект без строки в БД: очистка обязана
	// найти и удалить оба источника ключей.
	for _, client := range []struct {
		http *http.Client
		csrf string
	}{
		{state.OwnerClient, state.OwnerCSRF},
		{state.MemberClient, state.MemberCSRF},
	} {
		response := env.createExportAs(t, client.http, client.csrf)
		if response.Status != http.StatusCreated {
			t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
		}
	}
	keys := env.artifactKeysForSpace(t, state.SpaceID)
	if len(keys) != 2 {
		t.Fatalf("артефактов %d, ожидалось 2: %v", len(keys), keys)
	}
	orphanKey := env.exportPrefix + state.OwnerAccount + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("orphan export object"))
	keys = append(keys, orphanKey)

	createdAt := env.readSpaceDeletionByID(t, state.SpaceID).CreatedAt
	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}

	// До наступления срока очистка не начинается.
	if purged := env.mustProcessDue(t); purged != 0 {
		t.Fatalf("до срока очищено %d пространств", purged)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "pending_deletion" {
		t.Fatalf("пространство до срока в состоянии %q", got)
	}

	env.forceDeletionDue(t, state.SpaceID)
	env.forceArtifactExpiry(t, state.SpaceID)
	if purged := env.mustProcessDue(t); purged != 1 {
		t.Fatalf("очищено %d пространств, ожидалось 1", purged)
	}

	row := env.readSpaceDeletionByID(t, state.SpaceID)
	if row.State != "purged" || row.PurgedAt == nil || row.OwnerMembershipID != nil {
		t.Fatalf("строка spaces после очистки: %+v", row)
	}
	if !row.CreatedAt.Equal(createdAt) {
		t.Fatalf("очистка изменила created_at пространства: %s != %s", row.CreatedAt, createdAt)
	}

	for _, table := range []string{
		"accounts", "memberships", "sessions", "recovery_codes", "recovery_grants",
		"invitations", "ownership_transfers", "export_artifacts", "notifications",
		"audit_events", "purge_objects",
	} {
		if count := env.countByTable(t, table); count != 0 {
			t.Fatalf("после purged в %s осталось %d строк", table, count)
		}
	}

	for _, key := range keys {
		if env.objectExists(t, key) {
			t.Fatalf("после purged объект %q остался в S3", key)
		}
	}
	if count := env.objectCountUnder(t, env.exportPrefix); count != 0 {
		t.Fatalf("после purged под префиксом %d объектов", count)
	}

	// Повторный проход не создаёт второй очистки и не меняет purged_at.
	purgedAt := *row.PurgedAt
	if purged := env.mustProcessDue(t); purged != 0 {
		t.Fatalf("повторный проход очистил %d пространств", purged)
	}
	row = env.readSpaceDeletionByID(t, state.SpaceID)
	if row.PurgedAt == nil || !row.PurgedAt.Equal(purgedAt) {
		t.Fatalf("повторный проход изменил purged_at: %v != %s", row.PurgedAt, purgedAt)
	}
	if count := env.countByTable(t, "audit_events"); count != 0 {
		t.Fatalf("после purged осталось %d событий аудита", count)
	}

	// Старые сессии и данные доступа недоступны.
	if response := env.notificationsAs(t, state.OwnerClient); response.Status != http.StatusUnauthorized {
		t.Fatalf("старая сессия владельца вернула %d: %s", response.Status, response.string(t))
	}

	// Мастер первого запуска снова доступен, и новый setup создаёт одно
	// действующее пространство рядом с технической строкой purged.
	client := env.newClient(t)
	if response := env.getAs(t, client, "/v1/setup/status"); response.Status != http.StatusOK {
		t.Fatalf("GET /v1/setup/status вернул %d: %s", response.Status, response.string(t))
	}
	if response := env.performSetup(t, "second-owner", "Второй владелец", setupTestPassword); response.Status != http.StatusCreated {
		t.Fatalf("повторный setup вернул %d: %s", response.Status, response.string(t))
	}
	if count := env.countByTable(t, "spaces"); count != 2 {
		t.Fatalf("после повторного setup строк spaces %d, ожидалось 2", count)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после повторного setup аккаунтов %d, ожидалось 1", count)
	}
	if count := env.countByState(t, "spaces", "purged"); count != 1 {
		t.Fatalf("технических строк purged %d, ожидалось 1", count)
	}
	if count := env.countByState(t, "spaces", "active"); count != 1 {
		t.Fatalf("действующих пространств %d, ожидалось 1", count)
	}
}

// TestSpacePurgeResumesAfterFailure проверяет 8.5–8.7: переход в purging
// фиксируется до разрушительного действия, частичный отказ S3 не теряет
// манифест, а новый экземпляр Core API продолжает очистку.
func TestSpacePurgeResumesAfterFailure(t *testing.T) {
	var faults *faultStore
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		faults = &faultStore{ObjectStore: client}
		return faults
	})
	csrfToken := env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)
	spaceID := env.spaceID(t)

	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}
	keys := env.artifactKeysForSpace(t, spaceID)
	if len(keys) != 1 {
		t.Fatalf("артефактов %d, ожидался 1", len(keys))
	}
	orphanKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("orphan export object"))
	keys = append(keys, orphanKey)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)
	env.forceArtifactExpiry(t, spaceID)

	// Отказ перечисления: переход в purging уже зафиксирован, но ни один
	// объект и ни одна строка не удалены.
	faults.setFailList(true)
	if _, err := env.processDue(t); err == nil {
		t.Fatal("проход с недоступным перечислением S3 вернул успех")
	}
	if got := env.readSpaceDeletionByID(t, spaceID).State; got != "purging" {
		t.Fatalf("после отказа перечисления состояние %q, ожидалось purging", got)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после отказа перечисления аккаунтов %d", count)
	}
	if total, _ := env.countPurgeObjects(t, spaceID); total != 0 {
		t.Fatalf("после отказа перечисления в манифесте %d ключей", total)
	}

	// Отказ удаления после первого объекта: deleted_at фиксируется только для
	// успешно удалённых ключей.
	faults.setFailList(false)
	faults.setFailDeleteAfter(1)
	if _, err := env.processDue(t); err == nil {
		t.Fatal("проход с отказом удаления объекта вернул успех")
	}
	total, deleted := env.countPurgeObjects(t, spaceID)
	if total != len(keys) || deleted != 1 {
		t.Fatalf("манифест: всего %d, удалено %d, ожидалось %d и 1", total, deleted, len(keys))
	}
	if got := env.readSpaceDeletionByID(t, spaceID).State; got != "purging" {
		t.Fatalf("после частичного отказа состояние %q, ожидалось purging", got)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после частичного отказа аккаунтов %d", count)
	}

	// Новый экземпляр на той же схеме и префиксе продолжает очистку.
	restarted := env.restartWithExport(t, nil)
	if purged := restarted.mustProcessDue(t); purged != 1 {
		t.Fatalf("после перезапуска очищено %d пространств, ожидалось 1", purged)
	}
	if got := restarted.readSpaceDeletionByID(t, spaceID).State; got != "purged" {
		t.Fatalf("после перезапуска состояние %q, ожидалось purged", got)
	}
	for _, key := range keys {
		if restarted.objectExists(t, key) {
			t.Fatalf("после продолжения объект %q остался в S3", key)
		}
	}
	if count := restarted.countByTable(t, "accounts"); count != 0 {
		t.Fatalf("после продолжения аккаунтов %d", count)
	}
	if count := restarted.countByTable(t, "audit_events"); count != 0 {
		t.Fatalf("после продолжения осталось %d событий аудита", count)
	}
}

// TestSpacePurgeRejectsForeignManifestKey проверяет 8.6: ключ чужого аккаунта
// или вне приватного префикса не удаляется, очистка останавливается, а строки
// PostgreSQL остаются до разбора. Проверка выполняется и для манифеста,
// записанного в обход перечисления S3.
func TestSpacePurgeRejectsForeignManifestKey(t *testing.T) {
	cases := []struct {
		name         string
		key          func(*setupEnvironment) string
		createObject bool
	}{
		{
			name: "чужой аккаунт",
			key: func(env *setupEnvironment) string {
				return env.exportPrefix + "00000000-0000-4000-8000-000000000000/" + randomSuffix(t)
			},
			createObject: true,
		},
		{
			name: "чужой префикс",
			key: func(*setupEnvironment) string {
				return "media/" + randomSuffix(t)
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := newSetupEnvironmentWithExport(t)
			state := env.setupTwoMembers(t)
			if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
				setupTestPassword); response.Status != http.StatusOK {
				t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
			}
			env.forceDeletionDue(t, state.SpaceID)

			key := test.key(env)
			if test.createObject {
				env.putObject(t, key, []byte("foreign object"))
			}
			if _, err := env.schema.conn.Exec(testContext(t), `
				INSERT INTO purge_objects (space_id, object_key) VALUES ($1, $2)`,
				state.SpaceID, key); err != nil {
				t.Fatalf("не удалось записать чужой ключ в манифест: %v", err)
			}

			purged, err := env.processDue(t)
			if err == nil {
				t.Fatalf("очистка с чужим ключом вернула успех (очищено %d)", purged)
			}
			if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
				t.Fatalf("состояние после отказа %q, ожидалось purging", got)
			}
			if test.createObject && !env.objectExists(t, key) {
				t.Fatalf("объект %q удалён несмотря на запрет", key)
			}
			if total, deleted := env.countPurgeObjects(t, state.SpaceID); total != 1 || deleted != 0 {
				t.Fatalf("манифест: всего %d, удалено %d, ожидалось 1 и 0", total, deleted)
			}
			if count := env.countByTable(t, "accounts"); count != 2 {
				t.Fatalf("после отказа осталось аккаунтов %d", count)
			}
		})
	}
}

// TestSpacePurgeConcurrentPassesPurgeOnce проверяет advisory lock и
// идемпотентность: параллельные проходы не создают вторую очистку.
func TestSpacePurgeConcurrentPassesPurgeOnce(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []int
		errs    []error
	)
	for attempt := 0; attempt < 2; attempt++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			purged, err := env.deletions.ProcessDue(testContext(t), discardLogger())
			mu.Lock()
			defer mu.Unlock()
			results = append(results, purged)
			if err != nil {
				errs = append(errs, err)
			}
		}()
	}
	wg.Wait()

	if got := env.readSpaceDeletionByID(t, spaceID).State; got != "purged" {
		t.Fatalf("параллельные проходы оставили состояние %q: ошибки %v", got, errs)
	}
	total := 0
	for _, purged := range results {
		total += purged
	}
	if total != 1 {
		t.Fatalf("параллельные проходы очистили %d пространств: %v, ошибки %v", total, results, errs)
	}
	if count := env.countByTable(t, "audit_events"); count != 0 {
		t.Fatalf("параллельные проходы оставили %d событий аудита", count)
	}
}
