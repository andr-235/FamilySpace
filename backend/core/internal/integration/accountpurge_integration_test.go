//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// processDueAccounts выполняет один проход очистки аккаунтов против реальной
// PostgreSQL и реального S3-клиента окружения.
func (e *setupEnvironment) processDueAccounts(t *testing.T) (int, error) {
	t.Helper()
	return e.purge.ProcessDue(testContext(t), discardLogger())
}

func (e *setupEnvironment) mustPurgeDueAccounts(t *testing.T) int {
	t.Helper()
	purged, err := e.processDueAccounts(t)
	if err != nil {
		t.Fatalf("проход очистки аккаунтов завершился ошибкой: %v", err)
	}
	return purged
}

// setAccountDue задаёт срок очистки аккаунта в изолированной схеме. Дата
// создания сдвигается не позже срока, чтобы не нарушить CHECK схемы; значение
// приводится к точности PostgreSQL, чтобы граница срока проверялась ровно.
func (e *setupEnvironment) setAccountDue(t *testing.T, accountID string, due time.Time) {
	t.Helper()
	if _, err := e.schema.conn.Exec(testContext(t), `
		UPDATE accounts
		SET purge_due_at = $2, created_at = least(created_at, $2)
		WHERE id = $1`,
		accountID, due.UTC().Truncate(time.Microsecond)); err != nil {
		t.Fatalf("не удалось задать срок очистки аккаунта: %v", err)
	}
}

func (e *setupEnvironment) accountExists(t *testing.T, accountID string) bool {
	t.Helper()
	var exists bool
	if err := e.schema.conn.QueryRow(testContext(t),
		`SELECT EXISTS (SELECT 1 FROM accounts WHERE id = $1)`, accountID).Scan(&exists); err != nil {
		t.Fatalf("не удалось проверить аккаунт: %v", err)
	}
	return exists
}

func (e *setupEnvironment) countForAccount(t *testing.T, table, accountID string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		"SELECT count(*) FROM "+table+" WHERE account_id = $1", accountID)
}

func (e *setupEnvironment) insertAuditForMembership(t *testing.T, spaceID, membershipID string) string {
	t.Helper()
	var id string
	if err := e.schema.conn.QueryRow(testContext(t), `
		INSERT INTO audit_events (at, event, space_id, actor_membership_id, outcome, metadata)
		VALUES (now(), 'membership_ended', $1, $2, 'excluded', '{"reason":"excluded"}'::jsonb)
		RETURNING id::text`,
		spaceID, membershipID).Scan(&id); err != nil {
		t.Fatalf("не удалось создать событие аудита: %v", err)
	}
	return id
}

func (e *setupEnvironment) readAuditActor(t *testing.T, eventID string) *string {
	t.Helper()
	var actor *string
	if err := e.schema.conn.QueryRow(testContext(t),
		`SELECT actor_membership_id::text FROM audit_events WHERE id = $1`, eventID).Scan(&actor); err != nil {
		t.Fatalf("не удалось прочитать событие аудита: %v", err)
	}
	return actor
}

// excludeParticipant исключает второго участника реальным HTTP-запросом
// владельца: аккаунт переходит в pending_deletion, членство завершается.
func (e *setupEnvironment) excludeParticipant(t *testing.T, state twoMemberState) {
	t.Helper()
	response := e.removeMemberAs(t, state.OwnerClient, state.OwnerCSRF, state.MemberMember)
	if response.Status != http.StatusOK {
		t.Fatalf("исключение участника вернуло %d: %s", response.Status, response.string(t))
	}
}

// exportOnlySession входит исключённым аккаунтом после отзыва прежней сессии:
// это реальный сценарий export_only, а не подставленный cookie.
func (e *setupEnvironment) exportOnlySession(t *testing.T) (*http.Client, string) {
	t.Helper()
	client := e.newClient(t)
	csrfToken := e.loginParticipant(t, client)
	me := e.meAs(t, client)
	if me.Status != http.StatusOK {
		t.Fatalf("GET /v1/me в export_only вернул %d: %s", me.Status, me.string(t))
	}
	if scope, _ := me.json(t)["scope"].(string); scope != "export_only" {
		t.Fatalf("scope = %q, ожидался export_only", scope)
	}
	return client, csrfToken
}

func errorCode(t *testing.T, response setupResponse) string {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(response.Body, &body); err != nil {
		t.Fatalf("тело ответа не JSON: %v", err)
	}
	code, _ := body["code"].(string)
	return code
}

// TestAccountPurgeRemovesPersonalDataAfterRetention проверяет 9.1 на реальных
// PostgreSQL и SeaweedFS: данные доступа, завершённое членство, уведомления и
// артефакт экспорта удаляются, объект S3 удаляется, ссылка аудита обнуляется,
// а логин становится доступен только после очистки.
func TestAccountPurgeRemovesPersonalDataAfterRetention(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	memberClient, memberCSRF := env.exportOnlySession(t)

	// Артефакт экспорта: строка PostgreSQL и реальный объект S3.
	created := env.createExportAs(t, memberClient, memberCSRF)
	if created.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", created.Status, created.string(t))
	}
	token := exportToken(t, created)
	artifact := env.artifactByToken(t, token)
	if !env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект артефакта %q отсутствует до очистки", artifact.ObjectKey)
	}
	// Экспортное право не может переживать срок аккаунта: очистка его не
	// продлевает, а удаляет артефакт вместе с аккаунтом.
	pendingAccount := env.readAccount(t, state.MemberAccount)
	if pendingAccount.PurgeDueAt == nil {
		t.Fatal("срок аккаунта не зафиксирован")
	}
	if artifact.ExpiresAt.After(*pendingAccount.PurgeDueAt) {
		t.Fatalf("артефакт действует до %s, дольше срока аккаунта %s",
			artifact.ExpiresAt, *pendingAccount.PurgeDueAt)
	}

	// Резервный код и событие аудита, ссылающееся на удаляемое членство.
	codes, err := recovery.GenerateSet()
	if err != nil {
		t.Fatalf("резервные коды не созданы: %v", err)
	}
	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO recovery_codes (account_id, code_hash) VALUES ($1, $2)`,
		state.MemberAccount, codes[0].Hash()); err != nil {
		t.Fatalf("резервный код не записан: %v", err)
	}
	eventID := env.insertAuditForMembership(t, state.SpaceID, state.MemberMember)
	if got := env.notificationsCountFor(t, state.MemberAccount, "membership_excluded"); got != 1 {
		t.Fatalf("уведомлений об исключении %d, ожидалось 1", got)
	}

	// Логин занят до очистки: активация приглашения тем же логином отклоняется.
	invitationToken, _, _ := env.createInvitation(t, state.OwnerCSRF)
	probe := env.newClient(t)
	probeCSRF := env.fetchAuthCSRF(t, probe)
	before := env.activateInvitationAs(t, probe, probeCSRF, invitationToken,
		participantLogin, participantName, participantPassword)
	if before.Status != http.StatusConflict || errorCode(t, before) != "login_unavailable" {
		t.Fatalf("активация с занятым логином вернула %d %q, ожидался 409 login_unavailable",
			before.Status, errorCode(t, before))
	}

	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("очищено аккаунтов %d, ожидался 1", got)
	}

	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт остался после очистки")
	}
	for _, table := range []string{
		"sessions", "recovery_codes", "recovery_grants", "notifications", "export_artifacts",
	} {
		if got := env.countForAccount(t, table, state.MemberAccount); got != 0 {
			t.Fatalf("%s аккаунта: %d строк, ожидалось 0", table, got)
		}
	}
	if got := env.countRowsWhere(t, "memberships", "account_id = $1", state.MemberAccount); got != 0 {
		t.Fatalf("членств аккаунта: %d, ожидалось 0", got)
	}
	if env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект S3 %q остался после очистки", artifact.ObjectKey)
	}
	if actor := env.readAuditActor(t, eventID); actor != nil {
		t.Fatalf("аудит ссылается на удалённое членство: %v", *actor)
	}

	// Сессия export_only и восстановление по коду больше не работают.
	if me := env.meAs(t, memberClient); me.Status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/me после очистки вернул %d, ожидался 401", me.Status)
	}
	loginClient := env.newClient(t)
	if login := env.login(t, loginClient, participantLogin, participantPassword); login.Status != http.StatusUnauthorized {
		t.Fatalf("вход очищенного аккаунта вернул %d, ожидался 401", login.Status)
	}
	recoveryClient := env.newClient(t)
	recoveryCSRF := env.fetchAuthCSRF(t, recoveryClient)
	if verify := env.verifyRecovery(t, recoveryClient, recoveryCSRF, codes[0].Display()); verify.Status != http.StatusUnauthorized {
		t.Fatalf("проверка резервного кода после очистки вернула %d, ожидался 401", verify.Status)
	}

	// Повторный проход идемпотентен.
	if got := env.mustPurgeDueAccounts(t); got != 0 {
		t.Fatalf("повторный проход очистил %d аккаунтов, ожидалось 0", got)
	}

	// Логин освобождён: та же ссылка приглашения теперь создаёт аккаунт.
	probeAfter := env.newClient(t)
	probeAfterCSRF := env.fetchAuthCSRF(t, probeAfter)
	after := env.activateInvitationAs(t, probeAfter, probeAfterCSRF, invitationToken,
		participantLogin, participantName, participantPassword)
	if after.Status != http.StatusCreated {
		t.Fatalf("активация с освобождённым логином вернула %d: %s", after.Status, after.string(t))
	}
}

func (e *setupEnvironment) countRowsWhere(t *testing.T, table, condition string, args ...any) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		"SELECT count(*) FROM "+table+" WHERE "+condition, args...)
}

// TestAccountPurgeBoundaryKeepsActiveAccount проверяет границу срока: за
// секунду до срока аккаунт существует, ровно по сроку — подлежит очистке;
// активный аккаунт с purge_due_at NULL не затрагивается.
func TestAccountPurgeBoundaryKeepsActiveAccount(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	// Реальный выход/исключение задаёт ровно ended_at + 720 часов.
	account := env.readAccount(t, state.MemberAccount)
	membership := env.readMembership(t, state.MemberMember)
	if account.PurgeDueAt == nil || membership.EndedAt == nil || membership.PurgeDueAt == nil {
		t.Fatal("срок очистки не зафиксирован при исключении")
	}
	if want := membership.EndedAt.Add(720 * time.Hour); !membership.PurgeDueAt.Equal(want) {
		t.Fatalf("purge_due_at членства = %s, ожидалось ended_at + 720h = %s",
			membership.PurgeDueAt, want)
	}
	if !account.PurgeDueAt.Equal(*membership.PurgeDueAt) {
		t.Fatal("срок аккаунта не совпадает со сроком членства")
	}

	now := env.clock.Now().UTC().Truncate(time.Microsecond)
	env.setAccountDue(t, state.MemberAccount, now.Add(time.Second))
	if got := env.mustPurgeDueAccounts(t); got != 0 {
		t.Fatalf("за секунду до срока очищено %d аккаунтов, ожидалось 0", got)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт удалён до наступления срока")
	}

	env.setAccountDue(t, state.MemberAccount, now)
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("ровно по сроку очищено %d аккаунтов, ожидался 1", got)
	}
	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт не очищен ровно по сроку")
	}

	owner := env.readAccount(t, state.OwnerAccount)
	if owner.State != "active" || owner.PurgeDueAt != nil {
		t.Fatalf("активный аккаунт изменён: state=%q purge_due_at=%v", owner.State, owner.PurgeDueAt)
	}
}

// TestAccountPurgeAnonymizesHistoryContract проверяет 9.2 на временной таблице
// принятого контракта: после очистки author_id NULL, author_alias сохранён,
// строка публикации остаётся, в том числе при пространстве в pending_deletion.
// Это проверка контракта, а не реализация публикаций этапа 3.
func TestAccountPurgeAnonymizesHistoryContract(t *testing.T) {
	const alias = "Участник 2"
	const body = "общий текст публикации"

	for _, spaceState := range []string{"active", "pending_deletion"} {
		t.Run(spaceState, func(t *testing.T) {
			env := newSetupEnvironmentWithExport(t)
			state := env.setupTwoMembers(t)

			if _, err := env.schema.conn.Exec(testContext(t), `
				CREATE TABLE history_contract_probe (
					id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
					author_id uuid NULL REFERENCES accounts (id) ON DELETE SET NULL,
					author_alias text NOT NULL,
					body text NOT NULL
				)`); err != nil {
				t.Fatalf("временная таблица контракта не создана: %v", err)
			}
			if _, err := env.schema.conn.Exec(testContext(t), `
				INSERT INTO history_contract_probe (author_id, author_alias, body)
				VALUES ($1, $2, $3)`,
				state.MemberAccount, alias, body); err != nil {
				t.Fatalf("публикация контракта не создана: %v", err)
			}

			env.excludeParticipant(t, state)
			before := env.readAccount(t, state.MemberAccount)
			if before.PurgeDueAt == nil {
				t.Fatal("срок аккаунта не зафиксирован")
			}

			if spaceState == "pending_deletion" {
				if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
					setupTestPassword); response.Status != http.StatusOK {
					t.Fatalf("запуск удаления пространства вернул %d: %s",
						response.Status, response.string(t))
				}
				if after := env.readAccount(t, state.MemberAccount); !after.PurgeDueAt.Equal(*before.PurgeDueAt) {
					t.Fatalf("запуск удаления продлил срок аккаунта: %s → %s",
						before.PurgeDueAt, after.PurgeDueAt)
				}
				if response := env.cancelDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
					setupTestPassword); response.Status != http.StatusOK {
					t.Fatalf("отмена удаления вернула %d: %s", response.Status, response.string(t))
				}
				if after := env.readAccount(t, state.MemberAccount); !after.PurgeDueAt.Equal(*before.PurgeDueAt) {
					t.Fatalf("отмена удаления продлила срок аккаунта: %s → %s",
						before.PurgeDueAt, after.PurgeDueAt)
				}
				if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
					setupTestPassword); response.Status != http.StatusOK {
					t.Fatalf("повторный запуск удаления вернул %d: %s",
						response.Status, response.string(t))
				}
			}

			env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Minute))
			if got := env.mustPurgeDueAccounts(t); got != 1 {
				t.Fatalf("очищено аккаунтов %d, ожидался 1", got)
			}

			var (
				authorID *string
				savedAs  string
				saved    string
			)
			if err := env.schema.conn.QueryRow(testContext(t), `
				SELECT author_id::text, author_alias, body FROM history_contract_probe`).
				Scan(&authorID, &savedAs, &saved); err != nil {
				t.Fatalf("публикация контракта не прочитана: %v", err)
			}
			if authorID != nil {
				t.Fatalf("author_id = %v, ожидался NULL", *authorID)
			}
			if savedAs != alias {
				t.Fatalf("author_alias = %q, ожидалось %q", savedAs, alias)
			}
			if saved != body {
				t.Fatalf("текст публикации изменён: %q", saved)
			}

			if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != spaceState {
				t.Fatalf("состояние пространства %q, ожидалось %q", got, spaceState)
			}
			if env.accountExists(t, state.MemberAccount) {
				t.Fatal("аккаунт автора остался после очистки")
			}
		})
	}
}

// TestAccountPurgeConcurrentPasses проверяет, что два одновременных прохода не
// создают двойного удаления и не возвращают ошибку.
func TestAccountPurgeConcurrentPasses(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	const passes = 2
	results := make([]int, passes)
	errs := make([]error, passes)
	ctx := testContext(t)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < passes; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results[index], errs[index] = env.purge.ProcessDue(ctx, discardLogger())
		}(i)
	}
	close(start)
	wg.Wait()

	total := 0
	for i := 0; i < passes; i++ {
		if errs[i] != nil {
			t.Fatalf("проход %d завершился ошибкой: %v", i, errs[i])
		}
		total += results[i]
	}
	if total != 1 {
		t.Fatalf("суммарно очищено %d аккаунтов, ожидался 1", total)
	}
	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт остался после конкурентных проходов")
	}
}

// TestAccountPurgeAndSpacePurgeDoNotDeadlock запускает очистку аккаунта и
// очистку пространства одновременно. Оба прохода делят advisory-блокировку,
// поэтому не переплетаются и не образуют взаимоблокировку.
func TestAccountPurgeAndSpacePurgeDoNotDeadlock(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления пространства вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	ctx := testContext(t)
	for round := 0; round < 3; round++ {
		var (
			wg       sync.WaitGroup
			spaceErr error
			purgeErr error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, spaceErr = env.deletions.ProcessDue(ctx, discardLogger())
		}()
		go func() {
			defer wg.Done()
			_, purgeErr = env.purge.ProcessDue(ctx, discardLogger())
		}()
		wg.Wait()
		if spaceErr != nil {
			t.Fatalf("проход пространства завершился ошибкой: %v", spaceErr)
		}
		if purgeErr != nil {
			t.Fatalf("проход аккаунтов завершился ошибкой: %v", purgeErr)
		}
	}

	// Доводим очистку до конца: оба сервиса делят advisory-ключи, поэтому
	// занятость ключа штатно пропускает любой из двух проходов, а не только
	// очистку пространства. Повторяем оба прохода до состояния purged.
	for attempt := 0; attempt < 3; attempt++ {
		if env.readSpaceDeletionByID(t, state.SpaceID).State == "purged" {
			break
		}
		env.mustPurgeDueAccounts(t)
		env.mustProcessDue(t)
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

// TestAccountPurgeResumesAfterS3Failure проверяет продолжение после отказа
// листинга и удаления объекта: аккаунт не очищается частично, повтор
// завершает работу.
func TestAccountPurgeResumesAfterS3Failure(t *testing.T) {
	var faults *faultStore
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		faults = &faultStore{ObjectStore: client}
		return faults
	})
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	memberClient, memberCSRF := env.exportOnlySession(t)
	created := env.createExportAs(t, memberClient, memberCSRF)
	if created.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", created.Status, created.string(t))
	}
	artifact := env.artifactByToken(t, exportToken(t, created))
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	faults.setFailList(true)
	if _, err := env.processDueAccounts(t); err == nil {
		t.Fatal("проход с недоступным перечислением S3 вернул успех")
	}
	faults.setFailList(false)
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт удалён при отказе перечисления S3")
	}

	faults.setFailDeleteFor(artifact.ObjectKey)
	if _, err := env.processDueAccounts(t); err == nil {
		t.Fatal("проход с отказом удаления объекта вернул успех")
	}
	if !env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект %q удалён при отказе", artifact.ObjectKey)
	}
	if env.countForAccount(t, "export_artifacts", state.MemberAccount) != 1 {
		t.Fatal("строка артефакта удалена до успешного удаления S3")
	}

	faults.setFailDeleteFor("")
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("повторный проход очистил %d аккаунтов, ожидался 1", got)
	}
	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт остался после повторного прохода")
	}
	if env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект %q остался после повторного прохода", artifact.ObjectKey)
	}
}

// TestAccountPurgeRollsBackOnDatabaseFailure проверяет, что отказ PostgreSQL на
// последнем шаге не оставляет частично зафиксированной очистки.
func TestAccountPurgeRollsBackOnDatabaseFailure(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	memberClient, memberCSRF := env.exportOnlySession(t)
	created := env.createExportAs(t, memberClient, memberCSRF)
	if created.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", created.Status, created.string(t))
	}
	artifact := env.artifactByToken(t, exportToken(t, created))
	eventID := env.insertAuditForMembership(t, state.SpaceID, state.MemberMember)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	env.installFailTrigger(t, "fs_it_block_account_delete", "accounts", "BEFORE DELETE",
		"OLD.id = '"+state.MemberAccount+"'::uuid")
	if _, err := env.processDueAccounts(t); err == nil {
		t.Fatal("проход с отказом PostgreSQL вернул успех")
	}
	env.dropFailTrigger(t, "fs_it_block_account_delete", "accounts")

	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт удалён при отказе PostgreSQL")
	}
	if got := env.countForAccount(t, "sessions", state.MemberAccount); got == 0 {
		t.Fatal("сессии удалены при откате транзакции")
	}
	if got := env.countForAccount(t, "export_artifacts", state.MemberAccount); got != 1 {
		t.Fatalf("строк артефакта после отката: %d, ожидалась 1", got)
	}
	if got := env.countRowsWhere(t, "memberships", "account_id = $1", state.MemberAccount); got != 1 {
		t.Fatalf("членств после отката: %d, ожидалось 1", got)
	}
	if actor := env.readAuditActor(t, eventID); actor == nil || *actor != state.MemberMember {
		t.Fatalf("ссылка аудита изменена при откате: %v", actor)
	}

	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("повторный проход очистил %d аккаунтов, ожидался 1", got)
	}
	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт остался после повторного прохода")
	}
	if env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект %q остался после повторного прохода", artifact.ObjectKey)
	}
	if actor := env.readAuditActor(t, eventID); actor != nil {
		t.Fatalf("аудит ссылается на удалённое членство: %v", *actor)
	}
}

// TestAccountPurgeClearsSpaceManifest проверяет согласование с очисткой
// пространства: манифест purge_objects, уже содержащий артефакт аккаунта, не
// ломает последующий проход пространства после удаления аккаунта.
func TestAccountPurgeClearsSpaceManifest(t *testing.T) {
	var faults *faultStore
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		faults = &faultStore{ObjectStore: client}
		return faults
	})
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	memberClient, memberCSRF := env.exportOnlySession(t)
	created := env.createExportAs(t, memberClient, memberCSRF)
	if created.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", created.Status, created.string(t))
	}
	artifact := env.artifactByToken(t, exportToken(t, created))

	// Сроки в изолированной схеме сдвигаются в прошлое: тест не ждёт 720 часов.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE memberships
		SET ended_at = now() - interval '48 hours',
		    purge_due_at = now() - interval '24 hours'
		WHERE id = $1`, state.MemberMember); err != nil {
		t.Fatalf("срок членства не приближен: %v", err)
	}
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE export_artifacts
		SET created_at = now() - interval '48 hours',
		    expires_at = now() - interval '24 hours'
		WHERE account_id = $1`, state.MemberAccount); err != nil {
		t.Fatalf("срок артефакта не приближен: %v", err)
	}

	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления пространства вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)

	// Проход пространства фиксирует манифест и останавливается на отказе S3.
	faults.setFailDeleteFor(artifact.ObjectKey)
	if _, err := env.processDue(t); err == nil {
		t.Fatal("проход пространства с отказом S3 вернул успех")
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", got)
	}
	if total, deleted := env.countPurgeObjects(t, state.SpaceID); total == 0 || deleted != 0 {
		t.Fatalf("манифест: всего %d, удалено %d, ожидался непустой незавершённый манифест", total, deleted)
	}

	faults.setFailDeleteFor("")
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("очищено аккаунтов %d, ожидался 1", got)
	}
	if total, deleted := env.countPurgeObjects(t, state.SpaceID); total != 0 || deleted != 0 {
		t.Fatalf("манифест после очистки аккаунта: всего %d, удалено %d, ожидалось 0", total, deleted)
	}

	// Проход пространства продолжается без ошибки и завершает очистку.
	env.mustProcessDue(t)
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", got)
	}
}

// TestAccountPurgeStopsBeforeS3OnActiveMembership проверяет порядок проверок:
// нарушенный инвариант «активное членство у аккаунта в pending_deletion»
// обнаруживается до удаления объектов S3. Иначе откат транзакции оставил бы
// аккаунт без артефактов.
func TestAccountPurgeStopsBeforeS3OnActiveMembership(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	memberClient, memberCSRF := env.exportOnlySession(t)
	created := env.createExportAs(t, memberClient, memberCSRF)
	if created.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", created.Status, created.string(t))
	}
	artifact := env.artifactByToken(t, exportToken(t, created))

	// Прямое изменение состояния в изолированной схеме моделирует нарушенный
	// инвариант, который не создаётся прикладными транзакциями.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE memberships SET state = 'active', ended_at = NULL, purge_due_at = NULL
		WHERE id = $1`, state.MemberMember); err != nil {
		t.Fatalf("активное членство не смоделировано: %v", err)
	}
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	if _, err := env.processDueAccounts(t); err == nil {
		t.Fatal("проход с активным членством вернул успех")
	}
	if !env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект %q удалён до проверки активного членства", artifact.ObjectKey)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт очищен при активном членстве")
	}
	if got := env.countForAccount(t, "export_artifacts", state.MemberAccount); got != 1 {
		t.Fatalf("строк артефакта: %d, ожидалась 1", got)
	}

	// После устранения нарушения очистка продолжается.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE memberships SET state = 'ended', ended_at = now(), purge_due_at = now()
		WHERE id = $1`, state.MemberMember); err != nil {
		t.Fatalf("членство не завершено повторно: %v", err)
	}
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("очищено аккаунтов %d, ожидался 1", got)
	}
	if env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт остался после устранения нарушения")
	}
	if env.objectExists(t, artifact.ObjectKey) {
		t.Fatalf("объект %q остался после очистки", artifact.ObjectKey)
	}
}

// TestAccountPurgeRejectsForeignObjectKey проверяет границу префикса: ключ
// другого аккаунта в строке артефакта не удаляется, очистка останавливается.
func TestAccountPurgeRejectsForeignObjectKey(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	foreignKey := env.exportPrefix + state.OwnerAccount + "/foreign-" + randomSuffix(t)
	env.putObject(t, foreignKey, []byte("чужой объект"))
	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO export_artifacts (account_id, token_hash, object_key, created_at, expires_at, state)
		VALUES ($1, $2, $3, now(), now() + interval '1 hour', 'ready')`,
		state.MemberAccount, hashOf("foreign-key"), foreignKey); err != nil {
		t.Fatalf("строка артефакта с чужим ключом не создана: %v", err)
	}
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	if _, err := env.processDueAccounts(t); err == nil {
		t.Fatal("проход с чужим ключом вернул успех")
	}
	if !env.objectExists(t, foreignKey) {
		t.Fatalf("объект другого аккаунта %q удалён", foreignKey)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт очищен несмотря на чужой ключ")
	}
}
