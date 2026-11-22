//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"
)

// waitForLockedQuery ждёт, пока backend встанет в ожидание блокировки на
// запросе с указанным фрагментом. Ожидание ограничено дедлайном; sleep не
// используется как доказательство результата, только как шаг опроса.
func (e *setupEnvironment) waitForLockedQuery(t *testing.T, fragment string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var count int
		if err := e.schema.conn.QueryRow(testContext(t), `
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND pid <> pg_backend_pid()
			  AND state = 'active'
			  AND wait_event_type = 'Lock'
			  AND query LIKE $1`, fragment).Scan(&count); err != nil {
			t.Fatalf("не удалось прочитать pg_stat_activity: %v", err)
		}
		if count > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("запрос не встал в ожидание блокировки по фрагменту %q", fragment)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestOwnershipConfirmAndDeletionRaceKeepsSingleTransition проверяет 6.6:
// подтверждение передачи ждёт блокировку строки пространства, а после запуска
// удаления отклоняется, не меняя владельца.
func TestOwnershipConfirmAndDeletionRaceKeepsSingleTransition(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}
	ownerSessions := env.activeSessionsFor(t, state.OwnerAccount)
	memberSessions := env.activeSessionsFor(t, state.MemberAccount)

	ctx := testContext(t)
	conn, err := env.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("не удалось получить соединение: %v", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("не удалось начать транзакцию удаления: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Запуск удаления: блокировка пространства, неактивное состояние и отмена
	// pending-передачи — та же строка, что использует подтверждение.
	if _, err := tx.Exec(ctx, `
		UPDATE spaces
		SET state = 'pending_deletion',
		    deletion_started_at = now(),
		    purge_not_before = now() + interval '720 hours'
		WHERE id = $1`, state.SpaceID); err != nil {
		t.Fatalf("не удалось начать удаление: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ownership_transfers SET state = 'cancelled'
		WHERE space_id = $1 AND state = 'pending'`, state.SpaceID); err != nil {
		t.Fatalf("удаление не отменило передачу: %v", err)
	}

	payload, err := json.Marshal(map[string]string{"current_password": participantPassword})
	if err != nil {
		t.Fatalf("тело подтверждения не собрано: %v", err)
	}
	type result struct {
		status int
		body   []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		status, body, callErr := invitationCall(state.MemberClient, http.MethodPost,
			env.server.URL+"/v1/ownership-transfer/confirm", payload, state.MemberCSRF, "")
		done <- result{status: status, body: body, err: callErr}
	}()

	// Подтверждение обязано ждать блокировку пространства, а не менять
	// владельца параллельно с удалением.
	env.waitForLockedQuery(t, "%FROM spaces%FOR NO KEY UPDATE%")

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("не удалось зафиксировать удаление: %v", err)
	}
	response := <-done
	if response.err != nil {
		t.Fatalf("подтверждение не выполнено: %v", response.err)
	}
	if response.status != http.StatusConflict {
		t.Fatalf("подтверждение после удаления вернуло %d: %s", response.status, response.body)
	}
	var body map[string]any
	if err := json.Unmarshal(response.body, &body); err != nil {
		t.Fatalf("ответ не JSON: %v", err)
	}
	if body["code"] != "space_inactive" {
		t.Fatalf("код подтверждения после удаления = %v", body["code"])
	}

	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("проигравшее подтверждение сменило владельца на %s", owner)
	}
	if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
		t.Fatalf("передача после запуска удаления = %q", transfer.State)
	}
	if active := env.activeSessionsFor(t, state.OwnerAccount); active != ownerSessions {
		t.Fatalf("подтверждение отозвало сессии владельца: %d -> %d", ownerSessions, active)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active != memberSessions {
		t.Fatalf("подтверждение отозвало сессии участника: %d -> %d", memberSessions, active)
	}
	if count := env.count(t, "audit_events"); count != 1 {
		// Только ownership_transfer_initiated: подтверждение не выполнено.
		t.Fatalf("аудит после гонки содержит %d событий, ожидалось 1", count)
	}
}

// TestOwnershipConcurrentConfirmSucceedsOnce проверяет 6.2/6.6: два
// подтверждения из разных сессий дают ровно один переход владельца.
func TestOwnershipConcurrentConfirmSucceedsOnce(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	secondClient := env.newClient(t)
	secondCSRF := env.loginParticipant(t, secondClient)
	payload, err := json.Marshal(map[string]string{"current_password": participantPassword})
	if err != nil {
		t.Fatalf("тело подтверждения не собрано: %v", err)
	}

	type confirmResult struct {
		status int
		body   []byte
		err    error
	}
	start := make(chan struct{})
	results := make([]confirmResult, 2)
	var wait sync.WaitGroup
	for index, attempt := range []struct {
		client *http.Client
		csrf   string
	}{
		{state.MemberClient, state.MemberCSRF},
		{secondClient, secondCSRF},
	} {
		index := index
		attempt := attempt
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			status, body, callErr := invitationCall(attempt.client, http.MethodPost,
				env.server.URL+"/v1/ownership-transfer/confirm", payload, attempt.csrf, "")
			results[index] = confirmResult{status: status, body: body, err: callErr}
		}()
	}
	close(start)
	wait.Wait()

	successes := 0
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("конкурентное подтверждение не выполнено: %v", result.err)
		}
		switch result.status {
		case http.StatusOK:
			successes++
		case http.StatusConflict, http.StatusUnauthorized:
			// Передача уже закрыта или сессия отозвана победителем.
		default:
			t.Fatalf("неожиданный код конкурентного подтверждения %d: %s",
				result.status, result.body)
		}
	}
	if successes != 1 {
		t.Fatalf("успешных подтверждений %d, ожидалось 1", successes)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.MemberMember {
		t.Fatalf("владелец после гонки = %s, ожидался %s", owner, state.MemberMember)
	}
	if count := env.transferCount(t, "confirmed"); count != 1 {
		t.Fatalf("подтверждённых передач %d, ожидалась 1", count)
	}
	if count := env.transferCount(t, "pending"); count != 0 {
		t.Fatalf("после гонки осталось %d pending-передач", count)
	}
	confirmedNotifications := 0
	for _, item := range env.notificationsOf(t, state.MemberAccount) {
		if item["kind"] == "ownership_transfer_confirmed" {
			confirmedNotifications++
		}
	}
	if confirmedNotifications != 1 {
		t.Fatalf("подтверждений в уведомлениях %d, ожидалось 1", confirmedNotifications)
	}
}

// TestOwnershipConcurrentInitiateCreatesSinglePending проверяет 6.1: две
// одновременные инициации оставляют ровно одну pending-передачу.
func TestOwnershipConcurrentInitiateCreatesSinglePending(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	secondClient := env.newClient(t)
	secondCSRF := env.loginOwner(t, secondClient, setupTestPassword)
	payload, err := json.Marshal(map[string]string{"current_password": setupTestPassword})
	if err != nil {
		t.Fatalf("тело инициации не собрано: %v", err)
	}

	type initiateResult struct {
		status int
		body   []byte
		err    error
	}
	start := make(chan struct{})
	results := make([]initiateResult, 2)
	var wait sync.WaitGroup
	for index, attempt := range []struct {
		client *http.Client
		csrf   string
	}{
		{state.OwnerClient, state.OwnerCSRF},
		{secondClient, secondCSRF},
	} {
		index := index
		attempt := attempt
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			status, body, callErr := invitationCall(attempt.client, http.MethodPost,
				env.server.URL+"/v1/ownership-transfer", payload, attempt.csrf, "")
			results[index] = initiateResult{status: status, body: body, err: callErr}
		}()
	}
	close(start)
	wait.Wait()

	successes := 0
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("конкурентная инициация не выполнена: %v", result.err)
		}
		if result.status == http.StatusOK {
			successes++
			continue
		}
		if result.status != http.StatusConflict {
			t.Fatalf("неожиданный код конкурентной инициации %d: %s",
				result.status, result.body)
		}
		var body map[string]any
		if err := json.Unmarshal(result.body, &body); err != nil {
			t.Fatalf("ответ не JSON: %v", err)
		}
		if body["code"] != "ownership_transfer_pending" {
			t.Fatalf("код проигравшей инициации = %v", body["code"])
		}
	}
	if successes != 1 {
		t.Fatalf("успешных инициаций %d, ожидалась 1", successes)
	}
	if count := env.transferCount(t, "pending"); count != 1 {
		t.Fatalf("pending-передач %d, ожидалась 1", count)
	}
	requested := 0
	for _, item := range env.notificationsOf(t, state.MemberAccount) {
		if item["kind"] == "ownership_transfer_requested" {
			requested++
		}
	}
	if requested != 1 {
		t.Fatalf("приглашений к передаче %d, ожидалось 1", requested)
	}
}

// TestOwnershipConfirmRollsBackWhenNotificationFails проверяет атомарность
// подтверждения: сбой записи уведомления не меняет владельца и не отзывает
// сессии. Инъекция отказа выполняется триггером реального PostgreSQL.
func TestOwnershipConfirmRollsBackWhenNotificationFails(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	env.installFailTrigger(t, "fail_notifications", "notifications", "BEFORE INSERT", "")
	failed := env.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if failed.Status != http.StatusServiceUnavailable {
		t.Fatalf("подтверждение со сбоем уведомления вернуло %d: %s",
			failed.Status, failed.string(t))
	}
	if code := failed.json(t)["code"]; code != "unavailable" {
		t.Fatalf("код сбоя = %v", code)
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
		t.Fatalf("сбой оставил смену владельца: %s", owner)
	}
	if transfer := env.latestTransfer(t); transfer.State != "pending" {
		t.Fatalf("сбой изменил передачу на %q", transfer.State)
	}
	if active := env.activeSessionsFor(t, state.OwnerAccount); active == 0 {
		t.Fatal("сбой отозвал сессии владельца")
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active == 0 {
		t.Fatal("сбой отозвал сессии участника")
	}
	if count := env.count(t, "notifications"); count != 1 {
		t.Fatalf("после сбоя уведомлений %d, ожидалось только исходное", count)
	}

	env.dropFailTrigger(t, "fail_notifications", "notifications")
	repeated := env.confirmTransferAs(t, state.MemberClient, state.MemberCSRF, participantPassword)
	if repeated.Status != http.StatusOK {
		t.Fatalf("повторное подтверждение вернуло %d: %s", repeated.Status, repeated.string(t))
	}
	if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.MemberMember {
		t.Fatalf("после повтора владелец = %s", owner)
	}
	if count := env.count(t, "notifications"); count != 3 {
		t.Fatalf("уведомлений после успеха %d, ожидалось 3 (запрос + два подтверждения)", count)
	}
}

// TestOwnershipCancelRollsBackWhenNotificationFails проверяет атомарность
// отмены передачи.
func TestOwnershipCancelRollsBackWhenNotificationFails(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if initiated.Status != http.StatusOK {
		t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
	}

	env.installFailTrigger(t, "fail_notifications", "notifications", "BEFORE INSERT", "")
	failed := env.cancelTransferAs(t, state.OwnerClient, state.OwnerCSRF)
	if failed.Status != http.StatusServiceUnavailable {
		t.Fatalf("отмена со сбоем вернула %d: %s", failed.Status, failed.string(t))
	}
	if transfer := env.latestTransfer(t); transfer.State != "pending" {
		t.Fatalf("сбой отмены изменил передачу на %q", transfer.State)
	}
	env.dropFailTrigger(t, "fail_notifications", "notifications")

	retried := env.cancelTransferAs(t, state.OwnerClient, state.OwnerCSRF)
	if retried.Status != http.StatusOK {
		t.Fatalf("повторная отмена вернула %d: %s", retried.Status, retried.string(t))
	}
	if status := retried.json(t)["status"]; status != "ownership_transfer_cancelled" {
		t.Fatalf("status повторной отмены = %v", status)
	}
}

// TestMembershipEndRollsBackWhenAuditFails проверяет атомарность выхода:
// сбой аудита не завершает членство и не трогает аккаунт.
func TestMembershipEndRollsBackWhenAuditFails(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	env.installFailTrigger(t, "fail_audit", "audit_events", "BEFORE INSERT", "")
	failed := env.leaveAs(t, state.MemberClient, state.MemberCSRF)
	if failed.Status != http.StatusServiceUnavailable {
		t.Fatalf("выход со сбоем аудита вернул %d: %s", failed.Status, failed.string(t))
	}
	if membership := env.readMembership(t, state.MemberMember); membership.State != "active" {
		t.Fatalf("сбой завершил членство: %q", membership.State)
	}
	if account := env.readAccount(t, state.MemberAccount); account.State != "active" {
		t.Fatalf("сбой перевёл аккаунт в %q", account.State)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active == 0 {
		t.Fatal("сбой отозвал сессии участника")
	}
	env.dropFailTrigger(t, "fail_audit", "audit_events")

	repeated := env.leaveAs(t, state.MemberClient, state.MemberCSRF)
	if repeated.Status != http.StatusOK {
		t.Fatalf("повторный выход вернул %d: %s", repeated.Status, repeated.string(t))
	}
	if membership := env.readMembership(t, state.MemberMember); membership.State != "ended" {
		t.Fatalf("членство после успешного выхода = %q", membership.State)
	}
}

// TestOwnerRemoveRollsBackWhenNotificationFails проверяет атомарность
// исключения: сбой уведомления не оставляет исключённого активным.
func TestOwnerRemoveRollsBackWhenNotificationFails(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	env.installFailTrigger(t, "fail_notifications", "notifications", "BEFORE INSERT", "")
	failed := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if failed.Status != http.StatusServiceUnavailable {
		t.Fatalf("исключение со сбоем вернуло %d: %s", failed.Status, failed.string(t))
	}
	if membership := env.readMembership(t, state.MemberMember); membership.State != "active" {
		t.Fatalf("сбой исключения завершил членство: %q", membership.State)
	}
	if account := env.readAccount(t, state.MemberAccount); account.State != "active" {
		t.Fatalf("сбой исключения перевёл аккаунт в %q", account.State)
	}
	if active := env.activeSessionsFor(t, state.MemberAccount); active == 0 {
		t.Fatal("сбой исключения отозвал сессии участника")
	}
	env.dropFailTrigger(t, "fail_notifications", "notifications")

	repeated := env.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if repeated.Status != http.StatusOK {
		t.Fatalf("повторное исключение вернуло %d: %s", repeated.Status, repeated.string(t))
	}
	if count := env.countRowsKind(t, "membership_excluded"); count != 1 {
		t.Fatalf("уведомлений об исключении %d, ожидалось 1", count)
	}
}

// TestOwnershipConfirmAndPasswordChangeSerialize проверяет 6.3: смена пароля и
// подтверждение сериализуются блокировками account и transfer. В обоих
// порядках роли согласованы с терминальным состоянием передачи, а не с
// проигравшей операцией.
func TestOwnershipConfirmAndPasswordChangeSerialize(t *testing.T) {
	type callResult struct {
		status int
		body   []byte
		err    error
	}
	run := func(client *http.Client, url string, payload []byte, csrf string) <-chan callResult {
		done := make(chan callResult, 1)
		go func() {
			status, body, err := invitationCall(client, http.MethodPost,
				url, payload, csrf, "")
			done <- callResult{status: status, body: body, err: err}
		}()
		return done
	}

	t.Run("password change wins", func(t *testing.T) {
		env := newSetupEnvironment(t)
		state := env.setupTwoMembers(t)
		if initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); initiated.Status != http.StatusOK {
			t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
		}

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
			SELECT id::text FROM ownership_transfers
			WHERE space_id = $1 AND state = 'pending'
			FOR UPDATE`, state.SpaceID).Scan(&lockedID); err != nil {
			t.Fatalf("не удалось заблокировать передачу: %v", err)
		}

		changePayload, _ := json.Marshal(map[string]string{
			"current_password": setupTestPassword,
			"new_password":     "новый пароль после гонки",
		})
		changeDone := run(state.OwnerClient, env.server.URL+"/v1/auth/password",
			changePayload, state.OwnerCSRF)
		env.waitForLockedQuery(t, "%UPDATE ownership_transfers AS t%")

		confirmPayload, _ := json.Marshal(map[string]string{"current_password": participantPassword})
		confirmDone := run(state.MemberClient, env.server.URL+"/v1/ownership-transfer/confirm",
			confirmPayload, state.MemberCSRF)
		env.waitForLockedQuery(t, "%FROM accounts%FOR SHARE%")

		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("не удалось освободить передачу: %v", err)
		}
		change := <-changeDone
		confirm := <-confirmDone
		if change.err != nil || change.status != http.StatusOK {
			t.Fatalf("смена пароля: status=%d err=%v body=%s", change.status, change.err, change.body)
		}
		if confirm.err != nil || confirm.status != http.StatusConflict {
			t.Fatalf("подтверждение после отмены: status=%d err=%v body=%s",
				confirm.status, confirm.err, confirm.body)
		}
		if transfer := env.latestTransfer(t); transfer.State != "cancelled" {
			t.Fatalf("передача после гонки = %q, ожидалось cancelled", transfer.State)
		}
		if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.OwnerMember {
			t.Fatalf("проигравшее подтверждение сменило владельца на %s", owner)
		}
		if items := env.notificationsOf(t, state.MemberAccount); !hasNotification(items,
			"ownership_transfer_cancelled", "reason", "password_change") {
			t.Fatalf("участник не уведомлён об отмене сменой пароля: %v", items)
		}
	})

	t.Run("confirm wins", func(t *testing.T) {
		env := newSetupEnvironment(t)
		state := env.setupTwoMembers(t)
		if initiated := env.initiateTransferAs(t, state.OwnerClient, state.OwnerCSRF,
			setupTestPassword); initiated.Status != http.StatusOK {
			t.Fatalf("инициация вернула %d: %s", initiated.Status, initiated.string(t))
		}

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
			SELECT id::text FROM ownership_transfers
			WHERE space_id = $1 AND state = 'pending'
			FOR UPDATE`, state.SpaceID).Scan(&lockedID); err != nil {
			t.Fatalf("не удалось заблокировать передачу: %v", err)
		}

		confirmPayload, _ := json.Marshal(map[string]string{"current_password": participantPassword})
		confirmDone := run(state.MemberClient, env.server.URL+"/v1/ownership-transfer/confirm",
			confirmPayload, state.MemberCSRF)
		env.waitForLockedQuery(t, "%FROM ownership_transfers%FOR UPDATE%")

		changePayload, _ := json.Marshal(map[string]string{
			"current_password": setupTestPassword,
			"new_password":     "новый пароль после гонки",
		})
		changeDone := run(state.OwnerClient, env.server.URL+"/v1/auth/password",
			changePayload, state.OwnerCSRF)
		env.waitForLockedQuery(t, "%FROM accounts%FOR UPDATE%")

		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("не удалось освободить передачу: %v", err)
		}
		confirm := <-confirmDone
		change := <-changeDone
		if confirm.err != nil || confirm.status != http.StatusOK {
			t.Fatalf("подтверждение: status=%d err=%v body=%s", confirm.status, confirm.err, confirm.body)
		}
		// Подтверждение отзывает сессии обоих до коммита, поэтому смена пароля,
		// ждавшая блокировку аккаунта, получает 401 и не меняет учётные данные.
		if change.err != nil || change.status != http.StatusUnauthorized {
			t.Fatalf("смена пароля после подтверждения: status=%d err=%v body=%s",
				change.status, change.err, change.body)
		}
		if transfer := env.latestTransfer(t); transfer.State != "confirmed" {
			t.Fatalf("передача после гонки = %q, ожидалось confirmed", transfer.State)
		}
		if owner := env.spaceOwnerMembership(t, state.SpaceID); owner != state.MemberMember {
			t.Fatalf("подтверждение не сменило владельца: %s", owner)
		}
		for _, accountID := range []string{state.OwnerAccount, state.MemberAccount} {
			if active := env.activeSessionsFor(t, accountID); active != 0 {
				t.Fatalf("после подтверждения у %s осталось %d сессий", accountID, active)
			}
		}
		oldLogin := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword)
		if oldLogin.Status != http.StatusOK {
			t.Fatalf("пароль изменился при проигравшей смене: вход вернул %d", oldLogin.Status)
		}
	})
}
