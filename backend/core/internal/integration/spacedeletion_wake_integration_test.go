//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// wakeTokenCount читает длину неэкспортируемого канала пробуждения. Публичный
// API пакета не расширяется ради теста, а интеграционный пакет не имеет доступа
// к приватному полю. Чтение длины канала не извлекает токен и не мешает
// последующему управляемому проходу.
func wakeTokenCount(t *testing.T, service *spacedeletion.Service) int {
	t.Helper()
	field := reflect.ValueOf(service).Elem().FieldByName("wake")
	if !field.IsValid() || field.Kind() != reflect.Chan {
		t.Fatal("у сервиса нет канала пробуждения")
	}
	if field.Cap() != 1 {
		t.Fatalf("ёмкость канала пробуждения = %d, ожидалась 1", field.Cap())
	}
	return field.Len()
}

// gateStore блокирует операции S3 до закрытия gate и считает обращения.
// HTTP-переход не должен ни вызывать эти методы, ни ждать физической очистки.
type gateStore struct {
	export.ObjectStore

	gate chan struct{}

	mu      sync.Mutex
	lists   int
	deletes int
}

func (g *gateStore) ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	g.count(&g.lists)
	select {
	case <-g.gate:
		return g.ObjectStore.ListObjects(ctx, prefix)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *gateStore) DeleteObject(ctx context.Context, key string) error {
	g.count(&g.deletes)
	select {
	case <-g.gate:
		return g.ObjectStore.DeleteObject(ctx, key)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gateStore) count(counter *int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	*counter++
}

func (g *gateStore) calls() (lists, deletes int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lists, g.deletes
}

// installDeferredCommitFailure создаёт реальный отложенный constraint trigger:
// UPDATE и запись аудита проходят, а COMMIT отклоняется сервером. Это проверяет
// фактическую ошибку COMMIT без подмены PostgreSQL заглушкой.
func installDeferredCommitFailure(t *testing.T, env *setupEnvironment) func() {
	t.Helper()

	ctx := testContext(t)
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE FUNCTION fs_it_deferred_commit_failure() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected deferred commit failure';
		END;
		$$`); err != nil {
		t.Fatalf("не удалось создать функцию инъекции отказа COMMIT: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE CONSTRAINT TRIGGER fs_it_deferred_commit_failure
		AFTER UPDATE ON spaces
		DEFERRABLE INITIALLY DEFERRED
		FOR EACH ROW
		WHEN (NEW.state = 'purging')
		EXECUTE FUNCTION fs_it_deferred_commit_failure()`); err != nil {
		t.Fatalf("не удалось создать триггер инъекции отказа COMMIT: %v", err)
	}

	drop := func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = env.schema.conn.Exec(dropCtx,
			`DROP TRIGGER IF EXISTS fs_it_deferred_commit_failure ON spaces`)
		_, _ = env.schema.conn.Exec(dropCtx,
			`DROP FUNCTION IF EXISTS fs_it_deferred_commit_failure()`)
	}
	t.Cleanup(drop)
	return drop
}

// TestSpaceDeletionCheckDueCommitReleasesAndSignals проверяет реальный успешный
// COMMIT: освобождение обоих ключей до возврата, сигнал пробуждения, отсутствие
// повторного перехода и аудита, а также управляемый проход после сигнала.
func TestSpaceDeletionCheckDueCommitReleasesAndSignals(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("до перехода в канале %d токенов, ожидалось 0", got)
	}

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue вернул ошибку: %v", err)
	}
	if !transitioned {
		t.Fatal("CheckDue не зафиксировал переход")
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", state)
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("после подтверждённого COMMIT в канале %d токенов, ожидался 1", got)
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после CheckDue пул удерживает %d соединений", acquired)
	}
	if got := env.countRowsEvent(t, "space_purge_started", spaceID); got != 1 {
		t.Fatalf("событий space_purge_started: %d, ожидалось 1", got)
	}

	// Оба ключа свободны сразу после возврата CheckDue: сигнал не может
	// разбудить проход, который получит собственный PurgeLockKey занятым.
	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)

	repeated, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("повторный CheckDue вернул ошибку: %v", err)
	}
	if repeated {
		t.Fatal("повторный CheckDue выполнил второй переход")
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("повторная проверка изменила число токенов: %d", got)
	}
	if got := env.countRowsEvent(t, "space_purge_started", spaceID); got != 1 {
		t.Fatalf("повторный переход продублировал аудит: %d событий", got)
	}

	// Управляемый проход после получения токена: потребитель событийного цикла
	// относится к разделу 6 и здесь не проверяется.
	if purged := env.mustProcessDue(t); purged != 1 {
		t.Fatalf("проход очистил %d пространств, ожидалось 1", purged)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", state)
	}
}

// TestSpaceDeletionCheckDueFutureEffectiveAtDoesNotSignal проверяет, что
// ненаступивший срок не даёт перехода и сигнала.
func TestSpaceDeletionCheckDueFutureEffectiveAtDoesNotSignal(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	future := env.clock.Now().UTC().Add(2 * time.Hour)
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET purge_not_before = $2, purge_effective_at = $2 WHERE id = $1`,
		spaceID, future); err != nil {
		t.Fatalf("не удалось перенести срок очистки в будущее: %v", err)
	}

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue вернул ошибку: %v", err)
	}
	if transitioned {
		t.Fatal("CheckDue выполнил переход до наступления срока")
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("состояние пространства %q, ожидалось pending_deletion", state)
	}
	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("при ненаступившем сроке в канале %d токенов", got)
	}
	if purged := env.mustProcessDue(t); purged != 0 {
		t.Fatalf("проход очистил %d пространств до срока", purged)
	}
}

// TestSpaceDeletionCheckDueExportWindowDoesNotSignal проверяет активное окно
// экспорта: переход и сигнал не выполняются, артефакт и объект сохраняются.
func TestSpaceDeletionCheckDueExportWindowDoesNotSignal(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	var accountID string
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT account_id::text FROM memberships WHERE space_id = $1`, spaceID).Scan(&accountID); err != nil {
		t.Fatalf("не удалось прочитать аккаунт пространства: %v", err)
	}
	objectKey := env.objectKeyFor(t, accountID)
	env.putObject(t, objectKey, []byte("экспорт в пределах окна"))
	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO export_artifacts (account_id, token_hash, object_key, created_at, expires_at, state)
		VALUES ($1, $2, $3, now(), now() + interval '1 hour', 'ready')`,
		accountID, hashOf("wake-export-window"), objectKey); err != nil {
		t.Fatalf("строка артефакта не создана: %v", err)
	}

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue вернул ошибку: %v", err)
	}
	if transitioned {
		t.Fatal("CheckDue выполнил переход при активном окне экспорта")
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("состояние пространства %q, ожидалось pending_deletion", state)
	}
	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("при активном окне экспорта в канале %d токенов", got)
	}
	if !env.objectExists(t, objectKey) {
		t.Fatal("объект экспорта удалён до окончания окна")
	}
	if got := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts WHERE object_key = $1`, objectKey); got != 1 {
		t.Fatalf("строк артефакта: %d, ожидалась 1", got)
	}
}

// TestSpaceDeletionCheckDuePreservesAccountPurgeDeadline проверяет, что
// ненаступивший срок пространства не меняет личный срок аккаунта.
func TestSpaceDeletionCheckDuePreservesAccountPurgeDeadline(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)

	before := env.readMembership(t, state.MemberMember)
	if before.PurgeDueAt == nil {
		t.Fatal("у завершённого членства нет срока очистки")
	}

	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)

	transitioned, err := env.deletions.CheckDue(testContext(t), state.SpaceID)
	if err != nil {
		t.Fatalf("CheckDue вернул ошибку: %v", err)
	}
	if transitioned {
		t.Fatal("переход выполнен до окончания срока завершённого членства")
	}

	after := env.readMembership(t, state.MemberMember)
	if after.PurgeDueAt == nil || !after.PurgeDueAt.Equal(*before.PurgeDueAt) {
		t.Fatalf("срок очистки аккаунта изменился: было %v, стало %v",
			before.PurgeDueAt, after.PurgeDueAt)
	}
	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("при ненаступившем сроке аккаунта в канале %d токенов", got)
	}
}

// TestSpaceDeletionCheckDuePurgeLockBusyDoesNotSignal проверяет занятость
// первого ключа: перехода и сигнала нет, после освобождения ключа переход
// выполняется.
func TestSpaceDeletionCheckDuePurgeLockBusyDoesNotSignal(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, spacedeletion.PurgeLockKey)

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue при занятом ключе вернул ошибку: %v", err)
	}
	if transitioned {
		t.Fatal("CheckDue выполнил переход при занятом ключе")
	}
	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("при занятом ключе в канале %d токенов", got)
	}

	advisoryUnlock(t, holder, spacedeletion.PurgeLockKey)

	transitioned, err = env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue после освобождения ключа вернул ошибку: %v", err)
	}
	if !transitioned {
		t.Fatal("CheckDue не выполнил переход после освобождения ключа")
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("после успешного перехода в канале %d токенов, ожидался 1", got)
	}
}

// TestSpaceDeletionCheckDueCommitFailureDoesNotSignal проверяет реальную ошибку
// COMMIT через отложенный constraint trigger: переход откатывается, аудита нет,
// сигнала нет, повторная проверка после устранения причины работает.
func TestSpaceDeletionCheckDueCommitFailureDoesNotSignal(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	drop := installDeferredCommitFailure(t, env)

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if transitioned {
		t.Fatal("неуспешный COMMIT объявлен переходом")
	}
	if err == nil || !errors.Is(err, spacedeletion.ErrUnavailable) {
		t.Fatalf("CheckDue err = %v, ожидалась ErrUnavailable", err)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("состояние пространства %q, ожидалось pending_deletion", state)
	}
	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("при ошибке COMMIT в канале %d токенов", got)
	}
	if got := env.countRowsEvent(t, "space_purge_started", spaceID); got != 0 {
		t.Fatalf("неуспешный COMMIT записал %d событий аудита", got)
	}

	drop()

	transitioned, err = env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue после устранения причины вернул ошибку: %v", err)
	}
	if !transitioned {
		t.Fatal("CheckDue не выполнил переход после устранения причины")
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("после восстановления в канале %d токенов, ожидался 1", got)
	}
}

// TestSpaceDeletionStatusDoesNotTouchS3 проверяет границу HTTP и физической
// очистки: блокирующая S3-заглушка не вызывается, переход фиксируется, данные
// удаляются только отдельным проходом планировщика.
func TestSpaceDeletionStatusDoesNotTouchS3(t *testing.T) {
	gate := make(chan struct{})
	var store *gateStore
	env := newSetupEnvironmentWithExportStore(t, func(base *storage.Client) export.ObjectStore {
		store = &gateStore{ObjectStore: base, gate: gate}
		return store
	})
	t.Cleanup(func() { close(gate) })

	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	// Ограничение клиента делает зависание при ошибочном обращении к S3
	// видимым отказом, а не бесконечным ожиданием теста.
	env.client.Timeout = 5 * time.Second
	response := env.deletionStatusAs(t, env.client)
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/space/deletion вернул %d: %s", response.Status, response.string(t))
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", state)
	}
	if lists, deletes := store.calls(); lists != 0 || deletes != 0 {
		t.Fatalf("HTTP-запрос обратился к S3: list=%d delete=%d", lists, deletes)
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("после HTTP-перехода в канале %d токенов, ожидался 1", got)
	}
	if got := env.countByTable(t, "accounts"); got == 0 {
		t.Fatal("аккаунты удалены внутри HTTP-запроса")
	}
	if got := env.countByTable(t, "memberships"); got == 0 {
		t.Fatal("членства удалены внутри HTTP-запроса")
	}
}

// TestSpaceDeletionStatusKeepsHTTP200OnStorageFailure проверяет, что ошибка
// физической очистки после COMMIT не меняет HTTP-контракт: ответ 200 и
// фактическое состояние purging, пространство очистит следующий проход.
func TestSpaceDeletionStatusKeepsHTTP200OnStorageFailure(t *testing.T) {
	env := newSetupEnvironmentWithExportStore(t, func(base *storage.Client) export.ObjectStore {
		return &faultStore{ObjectStore: base, failList: true}
	})

	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	response := env.deletionStatusAs(t, env.client)
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/space/deletion вернул %d: %s", response.Status, response.string(t))
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", state)
	}

	if purged, err := env.processDue(t); err == nil || purged != 0 {
		t.Fatalf("проход при отказе S3 = (%d, %v), ожидалась ошибка без очистки", purged, err)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после отказа S3 пространство в %q, ожидалось purging", state)
	}
}

// TestSpaceDeletionStatusTransitionAllowsImmediatePass проверяет связку
// «HTTP-переход → немедленный проход»: после ответа 200 оба advisory-ключа
// свободны, а первый же проход очищает пространство без ожидания тика.
func TestSpaceDeletionStatusTransitionAllowsImmediatePass(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	response := env.deletionStatusAs(t, env.client)
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/space/deletion вернул %d: %s", response.Status, response.string(t))
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", state)
	}

	// Блокировки освобождены до записи токена: немедленный проход не получит
	// skipped_purge_lock от завершившегося HTTP-запроса.
	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)

	if purged := env.mustProcessDue(t); purged != 1 {
		t.Fatalf("немедленный проход очистил %d пространств, ожидалось 1", purged)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", state)
	}
}

// TestSpaceDeletionRestartContinuesPurgingWithoutToken проверяет, что новый
// экземпляр сервиса продолжает durable purging без локального сигнала старого
// процесса.
func TestSpaceDeletionRestartContinuesPurgingWithoutToken(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue вернул ошибку: %v", err)
	}
	if !transitioned {
		t.Fatal("CheckDue не зафиксировал переход")
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("старый экземпляр не получил сигнал: %d", got)
	}

	restarted := env.restartWithExport(t, nil)
	if got := wakeTokenCount(t, restarted.deletions); got != 0 {
		t.Fatalf("новый экземпляр унаследовал %d локальных токенов", got)
	}
	if purged := restarted.mustProcessDue(t); purged != 1 {
		t.Fatalf("первый проход нового экземпляра очистил %d пространств, ожидалось 1", purged)
	}
	if state := restarted.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", state)
	}
	if purged := restarted.mustProcessDue(t); purged != 0 {
		t.Fatalf("повторный проход очистил %d пространств, ожидалось 0", purged)
	}
}

// installPurgingNotification создаёт реальный триггер PostgreSQL, который
// сообщает о COMMIT перехода в purging. Уведомление доставляется только после
// подтверждённой сервером фиксации, поэтому служит барьером «после COMMIT» без
// ожидания по таймеру.
func installPurgingNotification(t *testing.T, env *setupEnvironment, channel string) {
	t.Helper()

	// Канал уникален для теста: имена уведомлений общие для базы, а не схемы.
	dropSQL := `DROP TRIGGER IF EXISTS fs_it_notify_purging ON spaces;
		DROP FUNCTION IF EXISTS fs_it_notify_purging()`
	drop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = env.schema.conn.Exec(ctx, dropSQL)
	}
	t.Cleanup(drop)

	ctx := testContext(t)
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE FUNCTION fs_it_notify_purging() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_notify('`+channel+`', NEW.id::text);
			RETURN NEW;
		END;
		$$`); err != nil {
		t.Fatalf("не удалось создать функцию уведомления о переходе: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE TRIGGER fs_it_notify_purging
		AFTER UPDATE OF state ON spaces
		FOR EACH ROW
		WHEN (NEW.state = 'purging')
		EXECUTE FUNCTION fs_it_notify_purging()`); err != nil {
		t.Fatalf("не удалось создать триггер уведомления о переходе: %v", err)
	}
}

// TestSpaceDeletionCheckDueCancelledAfterCommitKeepsTransition проверяет, что
// отмена родительского контекста после подтверждённого COMMIT не отменяет ни
// освобождение блокировок, ни локальный сигнал: durable-переход остаётся в
// PostgreSQL, а первый проход нового экземпляра продолжает очистку.
func TestSpaceDeletionCheckDueCancelledAfterCommitKeepsTransition(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	channel := "fs_it_cancel_" + randomSuffix(t)
	installPurgingNotification(t, env, channel)

	listener := connect(t, env.schema.dsn)
	if _, err := listener.Exec(testContext(t), "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		t.Fatalf("не удалось подписаться на уведомление: %v", err)
	}

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		transitioned bool
		err          error
	}
	done := make(chan outcome, 1)
	go func() {
		transitioned, err := env.deletions.CheckDue(parent, spaceID)
		done <- outcome{transitioned: transitioned, err: err}
	}()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer waitCancel()
	notification, err := listener.WaitForNotification(waitCtx)
	if err != nil {
		t.Fatalf("уведомление о COMMIT не получено: %v", err)
	}
	if notification.Payload != spaceID {
		t.Fatalf("уведомление относится к %q, ожидалось %q", notification.Payload, spaceID)
	}
	// Уведомление доставлено после COMMIT: отмена ниже уже не может отменить
	// durable-переход, но не должна помешать освобождению и сигналу.
	cancel()

	result := <-done
	if result.err != nil {
		t.Fatalf("CheckDue после отмены вернул ошибку: %v", result.err)
	}
	if !result.transitioned {
		t.Fatal("отмена после COMMIT потеряла подтверждённый переход")
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", state)
	}
	if got := wakeTokenCount(t, env.deletions); got != 1 {
		t.Fatalf("после отмены в канале %d токенов, ожидался 1", got)
	}

	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)

	// Локальный токен не переживает процесс, но durable-переход остаётся:
	// первый проход нового экземпляра продолжает очистку (3.5).
	restarted := env.restartWithExport(t, nil)
	if got := wakeTokenCount(t, restarted.deletions); got != 0 {
		t.Fatalf("новый экземпляр унаследовал %d локальных токенов", got)
	}
	if purged := restarted.mustProcessDue(t); purged != 1 {
		t.Fatalf("первый проход нового экземпляра очистил %d пространств, ожидалось 1", purged)
	}
	if state := restarted.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", state)
	}
}
