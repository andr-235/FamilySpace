//go:build integration

package integration

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/auditretention"
	"github.com/andr-235/familyspace/core/internal/ownerrecover"
)

// controlSecret — синтетический секрет для проверки, что аудит, логи и ответы
// не сохраняют пароль. Значение не является реальным секретом.
const controlSecret = "Control-Audit-Secret-9f4c1a"

func (e *setupEnvironment) processDueAudit(t *testing.T, logger *slog.Logger) (int, error) {
	t.Helper()
	return e.audit.ProcessDue(testContext(t), logger)
}

func (e *setupEnvironment) mustProcessDueAudit(t *testing.T) int {
	t.Helper()
	removed, err := e.processDueAudit(t, discardLogger())
	if err != nil {
		t.Fatalf("проход очистки аудита завершился ошибкой: %v", err)
	}
	return removed
}

// insertAuditEvent создаёт событие с допустимыми по контракту полями.
func (e *setupEnvironment) insertAuditEvent(
	t *testing.T, event, outcome, metadata string, at time.Time, spaceID, actorID any,
) string {
	t.Helper()
	var id string
	if err := e.schema.conn.QueryRow(testContext(t), `
		INSERT INTO audit_events (at, event, space_id, actor_membership_id, outcome, metadata)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)
		RETURNING id::text`,
		at.UTC().Truncate(time.Microsecond), event, spaceID, actorID, outcome, metadata,
	).Scan(&id); err != nil {
		t.Fatalf("не удалось создать событие аудита: %v", err)
	}
	return id
}

func (e *setupEnvironment) auditEventExists(t *testing.T, id string) bool {
	t.Helper()
	var exists bool
	if err := e.schema.conn.QueryRow(testContext(t),
		`SELECT EXISTS (SELECT 1 FROM audit_events WHERE id = $1)`, id).Scan(&exists); err != nil {
		t.Fatalf("не удалось проверить событие аудита: %v", err)
	}
	return exists
}

func (e *setupEnvironment) countAuditForSpace(t *testing.T, spaceID string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM audit_events WHERE space_id = $1`, spaceID)
}

// TestAuditInventoryOfFlows фиксирует границу механизма: настройка, вход,
// приглашение и экспорт не пишут события аудита, поэтому не могут сохранить
// их секреты. Lifecycle-события пишут только membership, ownership,
// spacedeletion и owner-recover.
func TestAuditInventoryOfFlows(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	if got := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM audit_events`); got != 0 {
		t.Fatalf("настройка, приглашение и вход записали %d событий аудита", got)
	}

	client := env.newClient(t)
	env.loginParticipant(t, client)
	created := env.createExportAs(t, state.MemberClient, state.MemberCSRF)
	if created.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", created.Status, created.string(t))
	}
	if response := env.changePasswordAs(t, state.MemberClient, state.MemberCSRF,
		participantPassword, "new participant password"); response.Status != http.StatusOK {
		t.Fatalf("смена пароля вернула %d: %s", response.Status, response.string(t))
	}
	if got := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM audit_events`); got != 0 {
		t.Fatalf("вход, экспорт и смена пароля записали %d событий аудита", got)
	}
}

func captureLogs() (*slog.Logger, *bytes.Buffer) {
	var buffer bytes.Buffer
	return slog.New(slog.NewTextHandler(&buffer, nil)), &buffer
}

// TestAuditRetentionBoundary проверяет 9.3: событие моложе 90 суток
// сохраняется, ровно на границе и старше — удаляется; повтор идемпотентен.
func TestAuditRetentionBoundary(t *testing.T) {
	env := newSetupEnvironment(t)
	now := env.clock.Now().UTC().Truncate(time.Microsecond)
	retention := 90 * 24 * time.Hour

	young := env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
		now.Add(-retention+time.Second), nil, nil)
	boundary := env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
		now.Add(-retention), nil, nil)
	old := env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
		now.Add(-retention-time.Second), nil, nil)

	if got := env.mustProcessDueAudit(t); got != 2 {
		t.Fatalf("удалено событий %d, ожидалось 2", got)
	}
	if !env.auditEventExists(t, young) {
		t.Fatal("событие моложе 90 суток удалено")
	}
	if env.auditEventExists(t, boundary) {
		t.Fatal("событие ровно на границе 90 суток не удалено")
	}
	if env.auditEventExists(t, old) {
		t.Fatal("событие старше 90 суток не удалено")
	}

	if got := env.mustProcessDueAudit(t); got != 0 {
		t.Fatalf("повторный проход удалил %d событий, ожидалось 0", got)
	}
}

// TestAuditRetentionBatches проверяет ограниченные батчи: проход удаляет
// больше одного батча и не трогает молодые события.
func TestAuditRetentionBatches(t *testing.T) {
	env := newSetupEnvironment(t)
	now := env.clock.Now().UTC()
	options := auditretention.DefaultOptions()
	options.BatchSize = 2
	service := auditretention.NewWithOptions(env.pool, env.clock.Now, options)

	for i := 0; i < 5; i++ {
		env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
			now.Add(-91*24*time.Hour-time.Duration(i)*time.Minute), nil, nil)
	}
	young := env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
		now.Add(-89*24*time.Hour), nil, nil)

	removed, err := service.ProcessDue(testContext(t), discardLogger())
	if err != nil {
		t.Fatalf("проход с батчами завершился ошибкой: %v", err)
	}
	if removed != 5 {
		t.Fatalf("удалено событий %d, ожидалось 5", removed)
	}
	if !env.auditEventExists(t, young) {
		t.Fatal("молодое событие удалено при батчевой очистке")
	}
}

// TestAuditRetentionConcurrentPasses проверяет, что конкурентные проходы не
// удаляют строки дважды и не возвращают ошибок.
func TestAuditRetentionConcurrentPasses(t *testing.T) {
	env := newSetupEnvironment(t)
	now := env.clock.Now().UTC()
	const total = 40
	for i := 0; i < total; i++ {
		env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
			now.Add(-100*24*time.Hour-time.Duration(i)*time.Second), nil, nil)
	}

	const passes = 3
	results := make([]int, passes)
	errs := make([]error, passes)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < passes; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results[index], errs[index] = env.audit.ProcessDue(testContext(t), discardLogger())
		}(i)
	}
	close(start)
	wg.Wait()

	sum := 0
	for i := 0; i < passes; i++ {
		if errs[i] != nil {
			t.Fatalf("проход %d завершился ошибкой: %v", i, errs[i])
		}
		sum += results[i]
	}
	if sum != total {
		t.Fatalf("суммарно удалено %d событий, ожидалось %d", sum, total)
	}
	if got := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM audit_events`); got != 0 {
		t.Fatalf("после конкурентных проходов осталось %d событий", got)
	}
}

// TestAuditRetentionRollsBackOnDatabaseFailure проверяет, что отказ PostgreSQL
// не оставляет частично удалённого батча и повтор продолжает очистку.
func TestAuditRetentionRollsBackOnDatabaseFailure(t *testing.T) {
	env := newSetupEnvironment(t)
	now := env.clock.Now().UTC()
	event := env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
		now.Add(-100*24*time.Hour), nil, nil)

	env.installFailTrigger(t, "fs_it_block_audit_delete", "audit_events", "BEFORE DELETE", "")
	if _, err := env.processDueAudit(t, discardLogger()); err == nil {
		t.Fatal("проход с отказом PostgreSQL вернул успех")
	}
	env.dropFailTrigger(t, "fs_it_block_audit_delete", "audit_events")
	if !env.auditEventExists(t, event) {
		t.Fatal("событие удалено несмотря на отказ PostgreSQL")
	}

	if got := env.mustProcessDueAudit(t); got != 1 {
		t.Fatalf("повторный проход удалил %d событий, ожидался 1", got)
	}
	if env.auditEventExists(t, event) {
		t.Fatal("событие осталось после повторного прохода")
	}
}

// TestAuditSpacePurgeDeletesYoungEvents проверяет досрочное удаление событий
// пространства независимо от 90-дневного срока.
func TestAuditSpacePurgeDeletesYoungEvents(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления пространства вернул %d: %s", response.Status, response.string(t))
	}
	young := env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
		env.clock.Now().UTC(), state.SpaceID, nil)
	env.forceDeletionDue(t, state.SpaceID)

	for attempt := 0; attempt < 3; attempt++ {
		if env.readSpaceDeletionByID(t, state.SpaceID).State == "purged" {
			break
		}
		env.mustProcessDue(t)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", got)
	}
	if env.auditEventExists(t, young) {
		t.Fatal("молодое событие пространства не удалено при очистке")
	}
}

// TestAuditAccountPurgeRemovesIdentifiers проверяет 9.4: после очистки
// аккаунта нельзя восстановить пользователя по оставшимся полям аудита.
func TestAuditAccountPurgeRemovesIdentifiers(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	account := env.readAccount(t, state.MemberAccount)
	memberEvent := env.insertAuditEvent(t, "space_deletion_started", "success",
		`{"purge_days":720}`, env.clock.Now().UTC(), state.SpaceID, state.MemberMember)

	logger, logs := captureLogs()
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))
	removed, err := env.purge.ProcessDue(testContext(t), logger)
	if err != nil {
		t.Fatalf("очистка аккаунта завершилась ошибкой: %v", err)
	}
	if removed != 1 {
		t.Fatalf("очищено аккаунтов %d, ожидался 1", removed)
	}

	// Ссылка на удалённое членство обнулена, но событие сохранено.
	var actor *string
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT actor_membership_id::text FROM audit_events WHERE id = $1`, memberEvent).
		Scan(&actor); err != nil {
		t.Fatalf("событие аудита не прочитано: %v", err)
	}
	if actor != nil {
		t.Fatalf("actor_membership_id = %v, ожидался NULL", *actor)
	}

	// Событие окончания членства удалено досрочно: роль и время в паре
	// указывают на человека.
	if got := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM audit_events WHERE space_id = $1 AND event = 'membership_ended'`,
		state.SpaceID); got != 0 {
		t.Fatalf("событий окончания членства осталось %d, ожидалось 0", got)
	}

	// Ни одно поле аудита не содержит логин, имя, account_id или id членства.
	var leaked int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM audit_events
		WHERE metadata IS NOT NULL AND (
			position(lower($1) in lower(metadata::text)) > 0
			OR position(lower($2) in lower(metadata::text)) > 0
			OR position($3::text in metadata::text) > 0
			OR position($4::text in metadata::text) > 0
		)`,
		account.Login, account.DisplayName, state.MemberAccount, state.MemberMember,
	).Scan(&leaked); err != nil {
		t.Fatalf("проверка идентификаторов аудита не выполнена: %v", err)
	}
	if leaked != 0 {
		t.Fatalf("в аудите осталось %d событий с идентификатором удалённого аккаунта", leaked)
	}

	// Восстановление через внешние ключи невозможно: членства и аккаунта нет.
	var joins int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*)
		FROM audit_events a
		JOIN memberships m ON m.id = a.actor_membership_id
		JOIN accounts acc ON acc.id = m.account_id
		WHERE acc.id = $1`, state.MemberAccount).Scan(&joins); err != nil {
		t.Fatalf("проверка восстановления идентичности не выполнена: %v", err)
	}
	if joins != 0 {
		t.Fatalf("аудит связывает %d записей с удалённым аккаунтом", joins)
	}

	// Журнал очистки содержит только непрозрачный account_id — это принятое
	// поведение 9.1. Логин и отображаемое имя в журнал не попадают.
	text := logs.String()
	for _, value := range []string{account.Login, account.DisplayName, controlSecret} {
		if value != "" && strings.Contains(text, value) {
			t.Fatalf("лог очистки содержит персональное значение %q", value)
		}
	}
}

// TestAuditAccountPurgeIgnoresEmptyDisplayName проверяет, что пустое
// отображаемое имя не превращается в совпадение со всеми событиями
// пространства и не удаляет аудит другого участника.
func TestAuditAccountPurgeIgnoresEmptyDisplayName(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	if _, err := env.schema.conn.Exec(testContext(t),
		`UPDATE accounts SET display_name = '' WHERE id = $1`, state.MemberAccount); err != nil {
		t.Fatalf("не удалось очистить отображаемое имя: %v", err)
	}

	ownerEvent := env.insertAuditEvent(t, "space_deletion_started", "success",
		`{"purge_days":720}`, env.clock.Now().UTC(), state.SpaceID, state.OwnerMember)
	memberEvent := env.insertAuditEvent(t, "space_deletion_started", "success",
		`{"purge_days":720}`, env.clock.Now().UTC(), state.SpaceID, state.MemberMember)

	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))
	if _, err := env.purge.ProcessDue(testContext(t), discardLogger()); err != nil {
		t.Fatalf("очистка аккаунта завершилась ошибкой: %v", err)
	}

	if !env.auditEventExists(t, ownerEvent) {
		t.Fatal("аудит владельца удалён из-за пустого отображаемого имени участника")
	}
	var actor *string
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT actor_membership_id::text FROM audit_events WHERE id = $1`, memberEvent).
		Scan(&actor); err != nil {
		t.Fatalf("событие участника не найдено: %v", err)
	}
	if actor != nil {
		t.Fatalf("actor_membership_id = %v, ожидался NULL", *actor)
	}
}

// TestAuditMembershipEndTimeInvariant проверяет, что слой записи берёт at
// аудита из той же переменной, что memberships.ended_at: очистка опирается на
// это точное совпадение для исключённого участника.
func TestAuditMembershipEndTimeInvariant(t *testing.T) {
	assertInvariant := func(t *testing.T, env *setupEnvironment, spaceID, outcome, wantActor string) {
		t.Helper()
		var (
			eventAt time.Time
			endedAt time.Time
			actor   string
		)
		if err := env.schema.conn.QueryRow(testContext(t), `
			SELECT at, actor_membership_id::text
			FROM audit_events
			WHERE space_id = $1 AND event = 'membership_ended' AND outcome = $2
			ORDER BY at DESC
			LIMIT 1`, spaceID, outcome).Scan(&eventAt, &actor); err != nil {
			t.Fatalf("событие окончания членства не найдено: %v", err)
		}
		if err := env.schema.conn.QueryRow(testContext(t), `
			SELECT ended_at
			FROM memberships
			WHERE space_id = $1 AND state = 'ended'
			ORDER BY ended_at DESC
			LIMIT 1`, spaceID).Scan(&endedAt); err != nil {
			t.Fatalf("завершённое членство не найдено: %v", err)
		}
		if !eventAt.Equal(endedAt) {
			t.Fatalf("at аудита %s не совпадает с ended_at %s", eventAt, endedAt)
		}
		if actor != wantActor {
			t.Fatalf("actor_membership_id = %s, ожидался %s", actor, wantActor)
		}
	}

	t.Run("leave", func(t *testing.T) {
		env := newSetupEnvironment(t)
		state := env.setupTwoMembers(t)
		if response := env.leaveAs(t, state.MemberClient, state.MemberCSRF); response.Status != http.StatusOK {
			t.Fatalf("выход участника вернул %d: %s", response.Status, response.string(t))
		}
		assertInvariant(t, env, state.SpaceID, "left", state.MemberMember)
	})

	t.Run("exclude", func(t *testing.T) {
		env := newSetupEnvironment(t)
		state := env.setupTwoMembers(t)
		env.excludeParticipant(t, state)
		assertInvariant(t, env, state.SpaceID, "excluded", state.OwnerMember)
	})
}

// TestAuditAccountPurgeKeepsOtherMembershipEvent проверяет точность раннего
// удаления: событие другого членства с тем же временем сохраняется, а
// собственный выход удалённого аккаунта удаляется даже при расхождении
// времени (actor_membership_id — точная связь).
func TestAuditAccountPurgeKeepsOtherMembershipEvent(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	ctx := testContext(t)
	var endedAt time.Time
	if err := env.schema.conn.QueryRow(ctx,
		`SELECT ended_at FROM memberships WHERE id = $1`, state.MemberMember).Scan(&endedAt); err != nil {
		t.Fatalf("не удалось прочитать ended_at участника: %v", err)
	}

	// Историческое членство другого аккаунта с тем же ended_at.
	otherAccount := insertAccount(t, ctx, env.schema.conn, "historical-member")
	var otherMembership string
	if err := env.schema.conn.QueryRow(ctx, `
		INSERT INTO memberships
			(space_id, account_id, slot, state, author_alias, joined_at, ended_at, purge_due_at)
		VALUES ($1, $2, 1, 'ended', 'Участник 1',
			$3::timestamptz - interval '1 hour', $3::timestamptz, $3::timestamptz + interval '720 hours')
		RETURNING id`,
		state.SpaceID, otherAccount, endedAt).Scan(&otherMembership); err != nil {
		t.Fatalf("не удалось создать историческое членство: %v", err)
	}
	otherEvent := env.insertAuditEvent(t, "membership_ended", "left",
		`{"reason":"left"}`, endedAt, state.SpaceID, otherMembership)

	// Собственный выход удаляемого аккаунта, записанный с расхождением времени:
	// actor_membership_id связывает его точно.
	mismatched := env.insertAuditEvent(t, "membership_ended", "left",
		`{"reason":"left"}`, endedAt.Add(-time.Hour), state.SpaceID, state.MemberMember)

	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))
	if _, err := env.purge.ProcessDue(ctx, discardLogger()); err != nil {
		t.Fatalf("очистка аккаунта завершилась ошибкой: %v", err)
	}

	if !env.auditEventExists(t, otherEvent) {
		t.Fatal("удалено событие другого членства с тем же ended_at")
	}
	if env.auditEventExists(t, mismatched) {
		t.Fatal("событие собственного выхода удаляемого аккаунта осталось")
	}
	if got := countRows(t, ctx, env.schema.conn,
		`SELECT count(*) FROM audit_events WHERE space_id = $1 AND event = 'membership_ended' AND outcome = 'excluded'`,
		state.SpaceID); got != 0 {
		t.Fatalf("событий исключения осталось %d, ожидалось 0", got)
	}
	if !env.accountExists(t, otherAccount) {
		t.Fatal("очистка затронула аккаунт другого членства")
	}
}

// TestOwnerRecoverAuditHasNoSecrets проверяет, что owner-recover не записывает
// пароль, коды и токены ни в аудит, ни в результат.
func TestOwnerRecoverAuditHasNoSecrets(t *testing.T) {
	env := newSetupEnvironment(t)
	state := env.setupTwoMembers(t)

	result, err := ownerrecover.New(env.pool).Recover(testContext(t), controlSecret)
	if err != nil {
		t.Fatalf("owner-recover завершился ошибкой: %v", err)
	}
	if result.AccountID != state.OwnerAccount || result.MembershipID != state.OwnerMember {
		t.Fatalf("owner-recover изменил не того владельца: %+v", result)
	}

	var metadataSource, metadataTarget string
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT metadata->>'source', metadata->>'target' FROM audit_events WHERE event = 'owner_recover'`).
		Scan(&metadataSource, &metadataTarget); err != nil {
		t.Fatalf("событие owner_recover не найдено: %v", err)
	}
	if metadataSource != "local_cli" || metadataTarget != "current_owner" {
		t.Fatalf("metadata owner_recover = %q/%q, ожидался закрытый набор",
			metadataSource, metadataTarget)
	}

	var leaked int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM audit_events
		WHERE position($1 in event) > 0
		   OR position($1 in outcome) > 0
		   OR position($1 in coalesce(metadata::text, '')) > 0`,
		controlSecret).Scan(&leaked); err != nil {
		t.Fatalf("проверка секретов аудита не выполнена: %v", err)
	}
	if leaked != 0 {
		t.Fatalf("аудит содержит контрольный секрет в %d записях", leaked)
	}
}

// TestAuditRetentionAndPurgeDoNotDeadlock запускает очистку аудита, аккаунта и
// пространства одновременно: каждая транзакция затрагивает audit_events, но
// не образует цикла ожидания.
func TestAuditRetentionAndPurgeDoNotDeadlock(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	now := env.clock.Now().UTC()
	for i := 0; i < 5; i++ {
		env.insertAuditEvent(t, "space_purge_started", "success", `{}`,
			now.Add(-100*24*time.Hour-time.Duration(i)*time.Second), state.SpaceID, nil)
	}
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
			auditErr error
		)
		wg.Add(3)
		go func() {
			defer wg.Done()
			_, spaceErr = env.deletions.ProcessDue(ctx, discardLogger())
		}()
		go func() {
			defer wg.Done()
			_, purgeErr = env.purge.ProcessDue(ctx, discardLogger())
		}()
		go func() {
			defer wg.Done()
			_, auditErr = env.audit.ProcessDue(ctx, discardLogger())
		}()
		wg.Wait()
		if spaceErr != nil {
			t.Fatalf("проход пространства завершился ошибкой: %v", spaceErr)
		}
		if purgeErr != nil {
			t.Fatalf("проход аккаунтов завершился ошибкой: %v", purgeErr)
		}
		if auditErr != nil {
			t.Fatalf("проход аудита завершился ошибкой: %v", auditErr)
		}
	}

	// Очистка аккаунтов и пространства делят advisory-ключи, поэтому занятость
	// ключа штатно пропускает любой из двух проходов. Финальный цикл повторяет
	// оба сервиса; проход аудита не повторяется, его отставание не мешает
	// достижению purged.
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
	if got := env.countAuditForSpace(t, state.SpaceID); got != 0 {
		t.Fatalf("событий аудита пространства: %d, ожидалось 0", got)
	}
}
