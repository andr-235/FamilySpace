//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// testPassTimeout оставляет запас на захват ключей, выборку пространств и
// первое удаление S3 в медленном CI. Production DefaultPassTimeout не меняется.
const testPassTimeout = 10 * time.Second

// purgeDeleteBarrier блокирует DeleteObject после allow успешных удалений до
// завершения контекста операции: барьер, а не пауза.
type purgeDeleteBarrier struct {
	export.ObjectStore
	allow int
	// release позволяет продолжить удаление после намеренной задержки.
	// nil означает «ждать только контекст операции».
	release <-chan struct{}
	mu      sync.Mutex
	deletes int
	entered chan struct{}
	once    sync.Once
}

func (s *purgeDeleteBarrier) DeleteObject(ctx context.Context, key string) error {
	s.mu.Lock()
	s.deletes++
	attempt := s.deletes
	s.mu.Unlock()

	if attempt > s.allow {
		s.once.Do(func() { close(s.entered) })
		select {
		case <-s.release:
			return s.ObjectStore.DeleteObject(ctx, key)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.ObjectStore.DeleteObject(ctx, key)
}

// waitBarrierEntered ждёт, пока проход дойдёт до заблокированного удаления.
func waitBarrierEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("проход не дошёл до заблокированного удаления S3")
	}
}

// assertAdvisoryKeysFree проверяет на реальном PostgreSQL, что оба ключа
// очистки можно взять отдельной сессией. Это доказательство освобождения, а не
// предположение по коду.
func assertAdvisoryKeysFree(t *testing.T, env *setupEnvironment) {
	t.Helper()
	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)
}

// assertPoolReturned проверяет, что проход не удерживает acquired-соединения
// пула.
func assertPoolReturned(t *testing.T, env *setupEnvironment) {
	t.Helper()
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("пул удерживает %d соединений после прохода", acquired)
	}
}

// waitAdvisoryKeysFree ждёт освобождения ключей сервером после закрытия
// исключённых соединений и подтверждает это наблюдаемым состоянием pg_locks.
func waitAdvisoryKeysFree(t *testing.T, env *setupEnvironment) {
	t.Helper()
	waitAdvisoryKeyReleased(t, connect(t, env.schema.dsn),
		spacedeletion.PurgeLockKey, export.ReconcileLockKey)
}

// startManagedRun запускает цикл Run с управляемыми таймерами и возвращает
// идемпотентную остановку, зарегистрированную в cleanup теста.
func startManagedRun(t *testing.T, svc *spacedeletion.Service, logger *slog.Logger,
	timers *managedRunTimers,
) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.RunWithManagedTimers(ctx, logger, timers)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(integrationRetryWatchdog):
			t.Fatalf("цикл Run не завершился после отмены")
		}
	}
	t.Cleanup(stop)
	return stop
}

// TestSpacePurgeRunSkipsBusyPurgeLockThenRetryPurges проверяет задачу 7.1 на
// реальных PostgreSQL и SeaweedFS: занятый PurgeLockKey даёт
// skipped_purge_lock (не no_work), планировщик взводит повтор 15 секунд и
// возвращает взятые ресурсы, а после освобождения ключа повтор завершает
// очистку.
func TestSpacePurgeRunSkipsBusyPurgeLockThenRetryPurges(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, spacedeletion.PurgeLockKey)

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	stop := startManagedRun(t, env.deletions, logger, timers)

	// Первый проход завершился пропуском по занятому ключу и взвёл повтор.
	if delay := timers.nextArm(t); delay != 15*time.Second {
		t.Fatalf("повтор после пропуска через %s, ожидалось 15s", delay)
	}
	skips := waitEventRecords(t, &logs, passSkippedEventName, 1)
	if skips[0]["outcome"] != string(spacedeletion.OutcomeSkippedPurgeLock) ||
		skips[0]["reason"] != "purge_lock_busy" {
		t.Fatalf("пропуск: outcome=%v reason=%v", skips[0]["outcome"], skips[0]["reason"])
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("после пропуска состояние %q, ожидалось pending_deletion", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после пропуска аккаунтов %d, ожидался 1", count)
	}

	// Проход вернул соединение пула; ключ очистки остаётся у внешнего holder,
	// а ключ сверки не удерживается вовсе.
	if got := advisoryKeyCount(t, holder, spacedeletion.PurgeLockKey); got != 1 {
		t.Fatalf("PurgeLockKey удерживают %d сессий, ожидалась 1 (holder)", got)
	}
	if got := advisoryKeyCount(t, holder, export.ReconcileLockKey); got != 0 {
		t.Fatalf("ReconcileLockKey удерживают %d сессий, ожидалось 0", got)
	}
	assertPoolReturned(t, env)

	advisoryUnlock(t, holder, spacedeletion.PurgeLockKey)
	timers.fireRetry(t)

	waitSpaceState(t, env, spaceID, "purged")
	assertPurgedRows(t, env, spaceID, accountID)
	timers.expectNoArm(t)
	assertAdvisoryKeysFree(t, env)

	stop()
	if !timers.isStopped() {
		t.Fatal("после отмены таймер и тикер не остановлены")
	}
}

// TestSpacePurgeRunSkipsBusyReconcileLockThenRetryPurges проверяет задачу 7.2:
// занятый ReconcileLockKey даёт skipped_reconcile_lock, уже взятый PurgeLockKey
// освобождается до возврата, а повтор после освобождения завершает очистку.
func TestSpacePurgeRunSkipsBusyReconcileLockThenRetryPurges(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, export.ReconcileLockKey)

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	stop := startManagedRun(t, env.deletions, logger, timers)

	if delay := timers.nextArm(t); delay != 15*time.Second {
		t.Fatalf("повтор после пропуска через %s, ожидалось 15s", delay)
	}
	skips := waitEventRecords(t, &logs, passSkippedEventName, 1)
	if skips[0]["outcome"] != string(spacedeletion.OutcomeSkippedReconcileLock) ||
		skips[0]["reason"] != "reconcile_lock_busy" {
		t.Fatalf("пропуск: outcome=%v reason=%v", skips[0]["outcome"], skips[0]["reason"])
	}

	// Первый ключ освобождён, хотя второй остаётся занят внешней сессией.
	if got := advisoryKeyCount(t, holder, spacedeletion.PurgeLockKey); got != 0 {
		t.Fatalf("PurgeLockKey удерживают %d сессий, ожидалось 0", got)
	}
	if got := advisoryKeyCount(t, holder, export.ReconcileLockKey); got != 1 {
		t.Fatalf("ReconcileLockKey удерживают %d сессий, ожидалась 1 (holder)", got)
	}
	assertPoolReturned(t, env)

	advisoryUnlock(t, holder, export.ReconcileLockKey)
	timers.fireRetry(t)

	waitSpaceState(t, env, spaceID, "purged")
	assertPurgedRows(t, env, spaceID, accountID)
	assertAdvisoryKeysFree(t, env)

	stop()
}

// installTransientPostgresFailure создаёт реальный BEFORE UPDATE триггер,
// который abort-ит переход в purging с SQLSTATE класса 08. Это управляемая
// временная ошибка сервера, а не подмена PostgreSQL заглушкой.
func installTransientPostgresFailure(t *testing.T, env *setupEnvironment) func() {
	t.Helper()

	ctx := testContext(t)
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE FUNCTION fs_it_transient_pg_failure() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected transient postgres failure' USING ERRCODE = '08006';
		END;
		$$`); err != nil {
		t.Fatalf("не удалось создать функцию инъекции временной ошибки: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE TRIGGER fs_it_transient_pg_failure
		BEFORE UPDATE ON spaces
		FOR EACH ROW
		WHEN (OLD.state = 'pending_deletion' AND NEW.state = 'purging')
		EXECUTE FUNCTION fs_it_transient_pg_failure()`); err != nil {
		t.Fatalf("не удалось создать триггер инъекции временной ошибки: %v", err)
	}

	drop := func() {
		execDrop := func(query, description string) {
			dropCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := env.schema.conn.Exec(dropCtx, query); err != nil {
				t.Errorf("не удалось снять %s: %v", description, err)
			}
		}
		execDrop(`DROP TRIGGER IF EXISTS fs_it_transient_pg_failure ON spaces`, "триггер временной ошибки")
		execDrop(`DROP FUNCTION IF EXISTS fs_it_transient_pg_failure()`, "функцию временной ошибки")
	}
	t.Cleanup(drop)
	return drop
}

// TestSpacePurgeTemporaryPostgresFailureRetriesAfterRecovery проверяет задачу
// 7.3 на реальном PostgreSQL: временная ошибка сервера даёт retryable_failure,
// не оставляет блокировок и соединений, а следующий проход после устранения
// причины завершает очистку.
func TestSpacePurgeTemporaryPostgresFailureRetriesAfterRecovery(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	drop := installTransientPostgresFailure(t, env)

	result := env.deletions.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomeRetryableFailure {
		t.Fatalf("исход %q, ожидался retryable_failure (err=%v)", result.Outcome, result.Err)
	}
	if result.Purged != 0 || result.Failed != 1 {
		t.Fatalf("счётчики purged=%d failed=%d, ожидалось 0/1", result.Purged, result.Failed)
	}
	if !errors.Is(result.Err, spacedeletion.ErrUnavailable) {
		t.Fatalf("ошибка %v, ожидалась ErrUnavailable", result.Err)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("после временной ошибки состояние %q, ожидалось pending_deletion", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после временной ошибки аккаунтов %d, ожидался 1", count)
	}
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)

	drop()
	result = env.deletions.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomeSucceeded || result.Purged != 1 {
		t.Fatalf("после восстановления исход %q purged=%d err=%v",
			result.Outcome, result.Purged, result.Err)
	}
	assertPurgedRows(t, env, spaceID, accountID)
}

// TestSpacePurgeManifestSurvivesPartialDeleteAndMissingObject проверяет задачу
// 7.4 на реальном SeaweedFS: манифест purge_objects сохраняется при частичном
// отказе, строки PostgreSQL не удаляются до завершения манифеста, а уже
// отсутствующий объект считается успехом и повтор завершает очистку.
func TestSpacePurgeManifestSurvivesPartialDeleteAndMissingObject(t *testing.T) {
	var faults *faultStore
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		faults = &faultStore{ObjectStore: client}
		return faults
	})
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}
	artifactKeys := env.artifactKeysForSpace(t, spaceID)
	if len(artifactKeys) != 1 {
		t.Fatalf("артефактов %d, ожидался 1", len(artifactKeys))
	}
	orphanKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("orphan export object"))

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)
	env.forceArtifactExpiry(t, spaceID)

	faults.setFailDeleteAfter(1)
	result := env.deletions.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomeRetryableFailure {
		t.Fatalf("исход %q, ожидался retryable_failure (err=%v)", result.Outcome, result.Err)
	}
	if result.Purged != 0 || result.Failed != 1 {
		t.Fatalf("счётчики purged=%d failed=%d, ожидалось 0/1", result.Purged, result.Failed)
	}
	var storageErr *storage.Error
	if !errors.As(result.Err, &storageErr) || storageErr.Kind != storage.FailureUnavailable {
		t.Fatalf("ошибка S3 потеряна или неверно классифицирована: %v", result.Err)
	}

	total, deleted := env.countPurgeObjects(t, spaceID)
	if total != 2 || deleted != 1 {
		t.Fatalf("манифест: всего %d, удалено %d, ожидалось 2 и 1", total, deleted)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после частичного отказа состояние %q, ожидалось purging", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("строки PostgreSQL удалены до завершения манифеста: аккаунтов %d", count)
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM memberships WHERE space_id = $1`, spaceID); count != 1 {
		t.Fatalf("членства удалены до завершения манифеста: %d", count)
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM spaces WHERE id = $1`, spaceID); count != 1 {
		t.Fatalf("строка spaces удалена до завершения манифеста: %d", count)
	}

	// Остаток исчезает из хранилища до повтора: отсутствующий объект не должен
	// остановить очистку.
	var remaining string
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT object_key FROM purge_objects
		WHERE space_id = $1 AND deleted_at IS NULL`, spaceID).Scan(&remaining); err != nil {
		t.Fatalf("не удалось прочитать остаток манифеста: %v", err)
	}
	deleteCtx, cancelDelete := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelDelete()
	if err := env.objectStore.DeleteObject(deleteCtx, remaining); err != nil {
		t.Fatalf("не удалось удалить остаток напрямую: %v", err)
	}

	faults.setFailDeleteAfter(0)
	result = env.deletions.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomeSucceeded || result.Purged != 1 {
		t.Fatalf("повтор: исход %q purged=%d err=%v",
			result.Outcome, result.Purged, result.Err)
	}
	assertPurgedRows(t, env, spaceID, accountID)
	if got := env.objectCountUnder(t, env.exportPrefix); got != 0 {
		t.Fatalf("после очистки осталось %d объектов S3", got)
	}
	if total, _ := env.countPurgeObjects(t, spaceID); total != 0 {
		t.Fatalf("после очистки в манифесте %d строк", total)
	}
}

// shortPassTimeoutService создаёт сервис очистки с укороченным PassTimeout и
// тем же хранилищем окружения. Предел относится только к тесту: production
// DefaultPassTimeout не меняется.
func shortPassTimeoutService(env *setupEnvironment, store export.ObjectStore,
	passTimeout time.Duration,
) *spacedeletion.Service {
	options := spacedeletion.DefaultOptions()
	options.ObjectPrefix = env.exportPrefix
	options.PassTimeout = passTimeout
	return spacedeletion.NewWithOptions(env.pool, store, env.clock.Now, options)
}

// TestSpacePurgePassTimeoutReleasesLocksAndResumes проверяет задачу 7.6 и
// сценарий таймаута после частичного прогресса на реальных PostgreSQL и
// SeaweedFS: истечение PassTimeout даёт timeout, сохраняет уже удалённые
// объекты, освобождает блокировки и соединения, а следующий проход завершает
// очистку в пределах своего бюджета.
func TestSpacePurgePassTimeoutReleasesLocksAndResumes(t *testing.T) {
	store := &purgeDeleteBarrier{allow: 1, entered: make(chan struct{})}
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		store.ObjectStore = client
		return store
	})
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}
	orphanKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("orphan export object"))

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)
	env.forceArtifactExpiry(t, spaceID)

	timeoutService := shortPassTimeoutService(env, store, testPassTimeout)
	result := timeoutService.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomeTimeout {
		t.Fatalf("исход %q, ожидался timeout (err=%v)", result.Outcome, result.Err)
	}
	if result.Purged != 0 {
		t.Fatalf("таймаут очистил %d пространств", result.Purged)
	}
	if !errors.Is(result.Err, context.DeadlineExceeded) {
		t.Fatalf("ошибка %v, ожидался DeadlineExceeded", result.Err)
	}

	total, deleted := env.countPurgeObjects(t, spaceID)
	if total != 2 || deleted < 1 {
		t.Fatalf("прогресс таймаута потерян: всего %d, удалено %d", total, deleted)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после таймаута состояние %q, ожидалось purging", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после таймаута аккаунтов %d, ожидался 1", count)
	}
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)

	restarted := env.restartWithExport(t, nil)
	if purged := restarted.mustProcessDue(t); purged != 1 {
		t.Fatalf("после таймаута очищено %d пространств, ожидалось 1", purged)
	}
	assertPurgedRows(t, restarted, spaceID, accountID)
}

// TestSpacePurgeCancelAfterPartialProgressPreservesProgress проверяет отмену
// после частичного прогресса: исход cancelled имеет приоритет, уже удалённые
// объекты отражены в манифесте, блокировки освобождены, а очистку завершает
// первый проход нового экземпляра.
func TestSpacePurgeCancelAfterPartialProgressPreservesProgress(t *testing.T) {
	store := &purgeDeleteBarrier{allow: 1, entered: make(chan struct{})}
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		store.ObjectStore = client
		return store
	})
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}
	orphanKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("orphan export object"))

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)
	env.forceArtifactExpiry(t, spaceID)

	parent, cancel := context.WithCancel(context.Background())
	finished := make(chan spacedeletion.PassResult, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		finished <- env.deletions.ProcessPass(parent)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(integrationRetryWatchdog):
			t.Errorf("проход не завершился после отмены")
		}
	})

	waitBarrierEntered(t, store.entered)
	cancel()

	var result spacedeletion.PassResult
	select {
	case result = <-finished:
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("проход не завершился после отмены")
	}
	if result.Outcome != spacedeletion.OutcomeCancelled {
		t.Fatalf("исход %q, ожидался cancelled (err=%v)", result.Outcome, result.Err)
	}
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("ошибка %v, ожидался context.Canceled", result.Err)
	}

	total, deleted := env.countPurgeObjects(t, spaceID)
	if total != 2 || deleted < 1 {
		t.Fatalf("прогресс отмены потерян: всего %d, удалено %d", total, deleted)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после отмены состояние %q, ожидалось purging", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после отмены аккаунтов %d, ожидался 1", count)
	}
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)

	restarted := env.restartWithExport(t, nil)
	if purged := restarted.mustProcessDue(t); purged != 1 {
		t.Fatalf("после отмены очищено %d пространств, ожидалось 1", purged)
	}
	assertPurgedRows(t, restarted, spaceID, accountID)
}

// TestSpacePurgeCleanupFailureKeepsPartialOutcome проверяет инвариант «Purged >
// 0 не превращает проход в успех» на реальном проходе очистки. Guard реально
// освобождает ключи, а отчёт освобождения подменяется через
// SetAcquireGuardForIntegration: серверная часть и матрица false/error/Close
// проверены TestCheckDueRealGuardReleaseFailureDoesNotSignal, здесь доказано
// отображение неподтверждённого отчёта в partial, а не фактическая утечка
// блокировки.
func TestSpacePurgeCleanupFailureKeepsPartialOutcome(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	keys := []int64{spacedeletion.PurgeLockKey, export.ReconcileLockKey}
	spacedeletion.SetAcquireGuardForIntegration(env.deletions,
		func(ctx context.Context) (pgadvisory.AcquireResult, func() pgadvisory.ReleaseReport) {
			result := pgadvisory.Acquire(ctx, env.pool, keys...)
			if result.Guard == nil {
				return result, nil
			}
			return result, func() pgadvisory.ReleaseReport {
				report := result.Guard.Release()
				report.OK = false
				report.UnlockError = errors.New("injected unlock failure")
				report.Reason = pgadvisory.ReasonAdvisoryUnlockFailed
				report.Excluded = true
				return report
			}
		})
	t.Cleanup(func() { spacedeletion.SetAcquireGuardForIntegration(env.deletions, nil) })

	result := env.deletions.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomePartial {
		t.Fatalf("исход %q, ожидался partial (purged=%d err=%v)",
			result.Outcome, result.Purged, result.Err)
	}
	if result.Purged != 1 {
		t.Fatalf("очищено %d пространств, ожидалось 1", result.Purged)
	}
	if !result.CleanupFailed || result.CleanupReason != "advisory_unlock_failed" {
		t.Fatalf("cleanup: failed=%t reason=%q", result.CleanupFailed, result.CleanupReason)
	}
	if result.Err == nil {
		t.Fatal("partial без ошибки: ошибка очистки потеряна")
	}

	// Фактическое освобождение всё равно произошло: подмена отчёта не скрыла
	// серверную утечку блокировки.
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)
	assertPurgedRows(t, env, spaceID, accountID)
}

// TestSpacePurgePermanentFailureDoesNotStopTicks проверяет сценарий постоянной
// ошибки на реальных PostgreSQL и SeaweedFS: исход permanent_failure не
// взводит ускоренный повтор, но штатный Tick продолжает проходы и после
// устранения нарушения данных завершает очистку.
func TestSpacePurgePermanentFailureDoesNotStopTicks(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	foreignKey := env.exportPrefix + "00000000-0000-4000-8000-000000000000/" + randomSuffix(t)
	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO purge_objects (space_id, object_key) VALUES ($1, $2)`,
		spaceID, foreignKey); err != nil {
		t.Fatalf("не удалось записать чужой ключ в манифест: %v", err)
	}

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	stop := startManagedRun(t, env.deletions, logger, timers)

	incomplete := waitEventRecords(t, &logs, passIncompleteEventName, 1)
	if incomplete[0]["outcome"] != string(spacedeletion.OutcomePermanentFailure) {
		t.Fatalf("исход %v, ожидался permanent_failure", incomplete[0]["outcome"])
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после постоянной ошибки состояние %q, ожидалось purging", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после постоянной ошибки аккаунтов %d, ожидался 1", count)
	}
	// permanent_failure не запускает ускоренный повтор.
	timers.expectNoArm(t)

	if _, err := env.schema.conn.Exec(testContext(t), `
		DELETE FROM purge_objects WHERE space_id = $1 AND object_key = $2`,
		spaceID, foreignKey); err != nil {
		t.Fatalf("не удалось устранить нарушение манифеста: %v", err)
	}

	timers.fireTick(t)
	waitSpaceState(t, env, spaceID, "purged")
	if got := len(eventRecords(parsePurgeLogRecords(t, &logs), passStartedEventName)); got < 2 {
		t.Fatalf("штатный Tick не запустил проход: started=%d", got)
	}
	assertPurgedRows(t, env, spaceID, accountID)

	stop()
}

// TestSpacePurgeTemporaryPostgresFailureRetriesInScheduler проверяет 7.3 через
// production-цикл: временная ошибка PostgreSQL даёт retryable_failure и повтор
// 15 секунд, не удерживая блокировки и соединения в ожидании.
func TestSpacePurgeTemporaryPostgresFailureRetriesInScheduler(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	drop := installTransientPostgresFailure(t, env)

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	stop := startManagedRun(t, env.deletions, logger, timers)

	if delay := timers.nextArm(t); delay != 15*time.Second {
		t.Fatalf("повтор после временной ошибки PostgreSQL через %s, ожидалось 15s", delay)
	}
	records := waitEventRecords(t, &logs, passIncompleteEventName, 1)
	if records[0]["outcome"] != string(spacedeletion.OutcomeRetryableFailure) {
		t.Fatalf("исход %v, ожидался retryable_failure", records[0]["outcome"])
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("после временной ошибки состояние %q, ожидалось pending_deletion", state)
	}
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)

	drop()
	timers.fireRetry(t)
	waitSpaceState(t, env, spaceID, "purged")
	assertPurgedRows(t, env, spaceID, accountID)
	timers.expectNoArm(t)

	stop()
}

// TestSpacePurgeSchedulerRetriesAfterPassTimeout проверяет 7.6 через цикл:
// PassTimeout даёт timeout, освобождает блокировки и соединения, а повтор
// завершает очистку.
func TestSpacePurgeSchedulerRetriesAfterPassTimeout(t *testing.T) {
	release := make(chan struct{})
	store := &purgeDeleteBarrier{allow: 1, release: release, entered: make(chan struct{})}
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		store.ObjectStore = client
		return store
	})
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	env.putObject(t, env.exportPrefix+accountID+"/"+randomSuffix(t), []byte("timeout first"))
	env.putObject(t, env.exportPrefix+accountID+"/"+randomSuffix(t), []byte("timeout second"))

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	timeoutService := shortPassTimeoutService(env, store, testPassTimeout)
	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	stop := startManagedRun(t, timeoutService, logger, timers)

	if delay := timers.nextArm(t); delay != 15*time.Second {
		t.Fatalf("повтор после таймаута через %s, ожидалось 15s", delay)
	}
	waitBarrierEntered(t, store.entered)
	records := waitEventRecords(t, &logs, passIncompleteEventName, 1)
	if records[0]["outcome"] != string(spacedeletion.OutcomeTimeout) ||
		records[0]["reason"] != "pass_timeout" {
		t.Fatalf("таймаут: outcome=%v reason=%v", records[0]["outcome"], records[0]["reason"])
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после таймаута состояние %q, ожидалось purging", state)
	}
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)

	close(release)
	timers.fireRetry(t)
	waitSpaceState(t, env, spaceID, "purged")
	assertPurgedRows(t, env, spaceID, accountID)
	if got := env.objectCountUnder(t, env.exportPrefix); got != 0 {
		t.Fatalf("после повтора осталось %d объектов S3", got)
	}
	timers.expectNoArm(t)

	stop()
}

// TestSpacePurgeWakeAndTickHonorEffectiveAt проверяет 7.7 на реальном
// планировщике: сигнал и штатный Tick выполняют проходы, но не начинают
// очистку до EffectiveAt; пространство остаётся pending_deletion, аккаунт и
// объект не удаляются, ускоренный повтор не взводится.
func TestSpacePurgeWakeAndTickHonorEffectiveAt(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}

	future := env.clock.Now().UTC().Add(time.Hour)
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces
		SET deletion_started_at = now() - interval '1 hour',
		    purge_not_before = $2,
		    purge_effective_at = $2
		WHERE id = $1`, spaceID, future); err != nil {
		t.Fatalf("не удалось отодвинуть срок очистки: %v", err)
	}
	orphanKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("inside effective window"))

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	stop := startManagedRun(t, env.deletions, logger, timers)

	waitEventRecords(t, &logs, passFinishedEventName, 1)
	timers.expectNoArm(t)

	env.deletions.SignalPurgeNeededForIntegration()
	waitEventRecords(t, &logs, passFinishedEventName, 2)
	timers.expectNoArm(t)

	timers.fireTick(t)
	waitEventRecords(t, &logs, passFinishedEventName, 3)
	timers.expectNoArm(t)

	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("до EffectiveAt состояние %q, ожидалось pending_deletion", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("до EffectiveAt аккаунтов %d, ожидался 1", count)
	}
	if !env.objectExists(t, orphanKey) {
		t.Fatal("до EffectiveAt объект удалён несмотря на срок очистки")
	}

	stop()
}

// TestSpacePurgeTwoRunsKeepRetryBudgetPerInstance проверяет 7.9 и границу
// N × 4 на эпизод для каждого экземпляра: два цикла Run на общей базе,
// постоянный отказ S3 и независимые управляемые таймеры дают каждому
// экземпляру один первоначальный проход и три ускоренных, после чего четвёртый
// повтор не взводится. Это не глобальное число проходов и не двойная очистка.
func TestSpacePurgeTwoRunsKeepRetryBudgetPerInstance(t *testing.T) {
	var store export.ObjectStore
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		store = &faultStore{ObjectStore: client, failList: true}
		return store
	})
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)
	objectKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, objectKey, []byte("retry budget"))

	// Переход в purging выполняет тестовая фикстура, чтобы бюджет двух
	// экземпляров измерялся на разрушительной работе, а не на гонке перехода.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE spaces SET state = 'purging', purge_started_at = now() WHERE id = $1`,
		spaceID); err != nil {
		t.Fatalf("не удалось перевести пространство в purging: %v", err)
	}

	secondPool, err := pgxpool.New(context.Background(), env.schema.dsn)
	if err != nil {
		t.Fatalf("второй пул не создан: %s", sanitized(err, env.schema.dsn))
	}
	t.Cleanup(secondPool.Close)
	options := spacedeletion.DefaultOptions()
	options.ObjectPrefix = env.exportPrefix
	second := spacedeletion.NewWithOptions(secondPool, store, env.clock.Now, options)

	instances := []struct {
		name   string
		svc    *spacedeletion.Service
		timers *managedRunTimers
		logs   *syncBuffer
	}{
		{name: "first", svc: env.deletions, timers: newManagedRunTimers(), logs: &syncBuffer{}},
		{name: "second", svc: second, timers: newManagedRunTimers(), logs: &syncBuffer{}},
	}
	for _, instance := range instances {
		logger := slog.New(slog.NewJSONHandler(instance.logs, nil))
		startManagedRun(t, instance.svc, logger, instance.timers)
		if delay := instance.timers.nextArm(t); delay != 15*time.Second {
			t.Fatalf("%s: первый повтор через %s, ожидалось 15s", instance.name, delay)
		}
	}

	for _, want := range []time.Duration{30 * time.Second, 60 * time.Second} {
		for _, instance := range instances {
			instance.timers.fireRetry(t)
			if delay := instance.timers.nextArm(t); delay != want {
				t.Fatalf("%s: повтор через %s, ожидалось %s", instance.name, delay, want)
			}
		}
	}

	for _, instance := range instances {
		instance.timers.fireRetry(t)
		waitEventRecords(t, instance.logs, retryExhaustedEventName, 1)
		instance.timers.expectNoArm(t)
		started := eventRecords(parsePurgeLogRecords(t, instance.logs), passStartedEventName)
		if len(started) != 4 {
			t.Fatalf("%s: проходов %d, ожидалось 1 первоначальный и 3 ускоренных",
				instance.name, len(started))
		}
	}

	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после исчерпания бюджета состояние %q, ожидалось purging", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после исчерпания бюджета аккаунтов %d, ожидался 1", count)
	}
	if !env.objectExists(t, objectKey) {
		t.Fatal("объект удалён, хотя все проходы завершились ошибкой перечисления")
	}
}

// timeoutCancelStore задерживает удаление до истечения PassTimeout, сохраняет
// наблюдённую ошибку контекста и отменяет родительский контекст цикла. Это
// барьер, а не пауза: момент отмены определяется фактическим deadline.
type timeoutCancelStore struct {
	export.ObjectStore
	allow    int
	mu       sync.Mutex
	deletes  int
	once     sync.Once
	entered  chan struct{}
	cancel   context.CancelFunc
	observed chan error
}

func (s *timeoutCancelStore) DeleteObject(ctx context.Context, key string) error {
	s.mu.Lock()
	s.deletes++
	attempt := s.deletes
	s.mu.Unlock()

	if attempt <= s.allow {
		return s.ObjectStore.DeleteObject(ctx, key)
	}
	s.once.Do(func() { close(s.entered) })
	<-ctx.Done()
	err := ctx.Err()
	select {
	case s.observed <- err:
	default:
		// Повторный заблокированный вызов не должен держать горутину.
	}
	s.cancel()
	return err
}

// TestSpacePurgeSimultaneousTimeoutAndCancelPrefersCancelled проверяет
// сценарий 7.11/design §5.7 №12: PassTimeout уже истёк, а родительский контекст
// отменён до вычисления результата; приоритет обязан остаться за cancelled,
// повтор не взводится, прогресс и блокировки не теряются.
func TestSpacePurgeSimultaneousTimeoutAndCancelPrefersCancelled(t *testing.T) {
	store := &timeoutCancelStore{
		allow:    1,
		entered:  make(chan struct{}),
		observed: make(chan error, 1),
	}
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		store.ObjectStore = client
		return store
	})
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	env.putObject(t, env.exportPrefix+accountID+"/"+randomSuffix(t), []byte("cancel first"))
	env.putObject(t, env.exportPrefix+accountID+"/"+randomSuffix(t), []byte("cancel second"))

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	service := shortPassTimeoutService(env, store, testPassTimeout)

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	store.cancel = cancel
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.RunWithManagedTimers(ctx, logger, timers)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(integrationRetryWatchdog):
			t.Errorf("цикл Run не завершился после отмены")
		}
	})

	waitBarrierEntered(t, store.entered)
	select {
	case err := <-store.observed:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("удаление наблюло %v, ожидался DeadlineExceeded PassTimeout", err)
		}
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("удаление не дождалось PassTimeout")
	}

	select {
	case <-done:
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("цикл Run не завершился после отмены родителя")
	}
	records := waitEventRecords(t, &logs, passIncompleteEventName, 1)
	if records[0]["outcome"] != string(spacedeletion.OutcomeCancelled) ||
		records[0]["reason"] != "context_cancelled" {
		t.Fatalf("одновременные timeout и отмена: outcome=%v reason=%v",
			records[0]["outcome"], records[0]["reason"])
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после отмены состояние %q, ожидалось purging", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после отмены аккаунтов %d, ожидался 1", count)
	}
	if total, deleted := env.countPurgeObjects(t, spaceID); total != 2 || deleted < 1 {
		t.Fatalf("прогресс отмены потерян: всего %d, удалено %d", total, deleted)
	}
	assertAdvisoryKeysFree(t, env)
	assertPoolReturned(t, env)
	timers.expectNoArm(t)
}

// TestSpacePurgeUnknownAcquireOnRealPoolIsRetryable проверяет неизвестный
// захват на реальном pgxpool: обе попытки получают соединение с остаточной
// блокировкой, соединения исключаются, проход даёт retryable_failure и не
// выдаёт отсутствие работы за успех.
func TestSpacePurgeUnknownAcquireOnRealPoolIsRetryable(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	ctx := testContext(t)
	config, err := pgxpool.ParseConfig(env.schema.dsn)
	if err != nil {
		t.Fatalf("не удалось разобрать DSN тестовой схемы: %s", sanitized(err, env.schema.dsn))
	}
	config.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatalf("второй пул не создан: %s", sanitized(err, env.schema.dsn))
	}
	t.Cleanup(pool.Close)

	first, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("не удалось получить соединение A: %v", err)
	}
	second, err := pool.Acquire(ctx)
	if err != nil {
		first.Release()
		t.Fatalf("не удалось получить соединение B: %v", err)
	}
	advisoryLock(t, first.Conn(), spacedeletion.PurgeLockKey)
	advisoryLock(t, second.Conn(), export.ReconcileLockKey)
	first.Release()
	second.Release()

	options := spacedeletion.DefaultOptions()
	options.ObjectPrefix = env.exportPrefix
	service := spacedeletion.NewWithOptions(pool, env.objectStore, env.clock.Now, options)

	result := service.ProcessPass(testContext(t))
	if result.Outcome != spacedeletion.OutcomeRetryableFailure {
		t.Fatalf("исход %q, ожидался retryable_failure (err=%v)", result.Outcome, result.Err)
	}
	if result.Purged != 0 || result.Failed != 0 {
		t.Fatalf("счётчики purged=%d failed=%d, ожидалось 0/0", result.Purged, result.Failed)
	}
	if !result.CleanupFailed || result.CleanupReason != "advisory_acquire_unknown" {
		t.Fatalf("cleanup: failed=%t reason=%q", result.CleanupFailed, result.CleanupReason)
	}
	if !errors.Is(result.Err, spacedeletion.ErrUnavailable) {
		t.Fatalf("ошибка %v, ожидалась ErrUnavailable", result.Err)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("после неизвестного захвата состояние %q, ожидалось pending_deletion", state)
	}
	if count := env.countByTable(t, "accounts"); count != 1 {
		t.Fatalf("после неизвестного захвата аккаунтов %d, ожидался 1", count)
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("пул удерживает %d соединений после исключения", acquired)
	}
	waitAdvisoryKeysFree(t, env)
}
