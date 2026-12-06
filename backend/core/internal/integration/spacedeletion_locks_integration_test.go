//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// advisoryTryLock пытается взять session-level advisory-блокировку на
// отдельном соединении. Возвращённое false означает, что ключ удерживает
// другая сессия.
func advisoryTryLock(t *testing.T, conn *pgx.Conn, key int64) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil {
		t.Fatalf("не удалось проверить advisory-блокировку %d: %v", key, err)
	}
	return locked
}

// advisoryLock берёт session-level advisory-блокировку и завершает тест, если
// ключ уже занят: сценарий требует монопольного удержания.
func advisoryLock(t *testing.T, conn *pgx.Conn, key int64) {
	t.Helper()
	if !advisoryTryLock(t, conn, key) {
		t.Fatalf("advisory-блокировка %d уже удерживается другой сессией", key)
	}
}

// advisoryUnlock освобождает ранее взятую session-level advisory-блокировку и
// подтверждает, что сервер вернул true.
func advisoryUnlock(t *testing.T, conn *pgx.Conn, key int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var unlocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, key).Scan(&unlocked); err != nil {
		t.Fatalf("не удалось освободить advisory-блокировку %d: %v", key, err)
	}
	if !unlocked {
		t.Fatalf("pg_advisory_unlock(%d) вернул false", key)
	}
}

// TestSpacePurgeAdvisoryLocksReleasedAfterPass проверяет на реальном
// PostgreSQL, что обычный проход очистки не оставляет удерживаемых ключей и
// acquired-соединений пула: оба ключа можно сразу взять другой сессией.
func TestSpacePurgeAdvisoryLocksReleasedAfterPass(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)

	if purged := env.mustProcessDue(t); purged != 0 {
		t.Fatalf("пустой проход очистил %d пространств", purged)
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после прохода пул удерживает %d соединений", acquired)
	}

	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)
}

// TestSpacePurgeReconcileBusyReleasesPurgeLock проверяет частичный захват:
// при занятом ключе сверки проход пропускается, а уже взятый ключ очистки
// освобождается до возврата соединения в пул.
func TestSpacePurgeReconcileBusyReleasesPurgeLock(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, export.ReconcileLockKey)

	purged, err := env.processDue(t)
	if err != nil {
		t.Fatalf("проход при занятом ключе сверки завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("проход при занятом ключе сверки очистил %d пространств", purged)
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после частичного захвата пул удерживает %d соединений", acquired)
	}

	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	if advisoryTryLock(t, probe, export.ReconcileLockKey) {
		t.Fatal("ключ сверки освобождён при занятости, хотя удерживался другой сессией")
	}

	advisoryUnlock(t, holder, export.ReconcileLockKey)
}

// TestSpaceDeletionCheckDueReconcileBusySkips проверяет путь CheckDue: при
// занятом ключе сверки переход не выполняется, ошибки нет, пространство
// остаётся в pending_deletion.
func TestSpaceDeletionCheckDueReconcileBusySkips(t *testing.T) {
	env := newSetupEnvironment(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, export.ReconcileLockKey)

	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue при занятом ключе сверки вернул ошибку: %v", err)
	}
	if transitioned {
		t.Fatal("CheckDue выполнил переход при занятом ключе сверки")
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("пространство перешло в %q при занятом ключе сверки", state)
	}

	advisoryUnlock(t, holder, export.ReconcileLockKey)
}

// TestSpacePurgeBusyPurgeLockSkipsDueSpace проверяет, что занятость первого
// ключа не запускает доменную очистку: пространство со сроком остаётся
// pending_deletion, ключ сверки не захватывается.
func TestSpacePurgeBusyPurgeLockSkipsDueSpace(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, spacedeletion.PurgeLockKey)

	purged, err := env.processDue(t)
	if err != nil {
		t.Fatalf("проход при занятом ключе очистки завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("проход при занятом ключе очистки очистил %d пространств", purged)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("пространство очищено при занятом ключе очистки: %q", state)
	}

	probe := connect(t, env.schema.dsn)
	if !advisoryTryLock(t, probe, export.ReconcileLockKey) {
		t.Fatal("ключ сверки удерживается после пропуска по ключу очистки")
	}
	advisoryUnlock(t, probe, export.ReconcileLockKey)

	advisoryUnlock(t, holder, spacedeletion.PurgeLockKey)
}

// TestSpacePurgeCancelledParentLeavesNoLocks проверяет на реальном PostgreSQL,
// что отмена родителя до захвата не оставляет advisory-блокировок и
// acquired-соединений пула: проход завершается безопасной ошибкой, оба ключа
// сразу доступны другой сессии.
func TestSpacePurgeCancelledParentLeavesNoLocks(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	purged, err := env.deletions.ProcessDue(ctx, discardLogger())
	if purged != 0 {
		t.Fatalf("отменённый проход очистил %d пространств", purged)
	}
	if !errors.Is(err, spacedeletion.ErrUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessDue err = %v, ожидалась ErrUnavailable с context.Canceled", err)
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после отменённого прохода пул удерживает %d соединений", acquired)
	}

	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)
}

// TestSpaceDeletionCheckDueCancelledParentLeavesNoLocks проверяет путь
// CheckDue: завершение родителя не освобождает чужие блокировки, не выполняет
// переход и не оставляет удерживаемых ключей или соединений.
func TestSpaceDeletionCheckDueCancelledParentLeavesNoLocks(t *testing.T) {
	env := newSetupEnvironment(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	transitioned, err := env.deletions.CheckDue(ctx, spaceID)
	if transitioned {
		t.Fatal("CheckDue выполнил переход при завершённом родителе")
	}
	if !errors.Is(err, spacedeletion.ErrUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckDue err = %v, ожидалась ErrUnavailable с context.Canceled", err)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "pending_deletion" {
		t.Fatalf("пространство перешло в %q при завершённом родителе", state)
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после CheckDue пул удерживает %d соединений", acquired)
	}

	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	advisoryLock(t, probe, export.ReconcileLockKey)
	advisoryUnlock(t, probe, export.ReconcileLockKey)
}
