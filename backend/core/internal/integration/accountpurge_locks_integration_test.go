//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/accountpurge"
	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// TestAccountPurgeAdvisoryLocksReleasedAfterPass проверяет на реальном
// PostgreSQL, что обычный проход не оставляет удерживаемых ключей и
// acquired-соединений пула.
func TestAccountPurgeAdvisoryLocksReleasedAfterPass(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)

	purged, err := env.processDueAccounts(t)
	if err != nil {
		t.Fatalf("пустой проход завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("пустой проход очистил %d аккаунтов", purged)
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

// TestAccountPurgeBusyPurgeLockSkips проверяет занятость первого ключа:
// проход пропускается без ошибки, аккаунт не очищается, ключ сверки не
// захватывается, а после освобождения повтор завершает работу.
func TestAccountPurgeBusyPurgeLockSkips(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, spacedeletion.PurgeLockKey)

	purged, err := env.processDueAccounts(t)
	if err != nil {
		t.Fatalf("проход при занятом ключе очистки завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("проход при занятом ключе очистил %d аккаунтов", purged)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт очищен при занятом ключе очистки")
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после пропуска пул удерживает %d соединений", acquired)
	}

	probe := connect(t, env.schema.dsn)
	if !advisoryTryLock(t, probe, export.ReconcileLockKey) {
		t.Fatal("ключ сверки удерживается после пропуска по ключу очистки")
	}
	advisoryUnlock(t, probe, export.ReconcileLockKey)

	advisoryUnlock(t, holder, spacedeletion.PurgeLockKey)
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("повторный проход очистил %d аккаунтов, ожидался 1", got)
	}
}

// TestAccountPurgeReconcileBusyReleasesPurgeLock проверяет частичный захват:
// при занятом ключе сверки первый ключ освобождается, проход пропускается без
// ошибки, а после освобождения повтора очистка завершается.
func TestAccountPurgeReconcileBusyReleasesPurgeLock(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	holder := connect(t, env.schema.dsn)
	advisoryLock(t, holder, export.ReconcileLockKey)

	purged, err := env.processDueAccounts(t)
	if err != nil {
		t.Fatalf("проход при занятом ключе сверки завершился ошибкой: %v", err)
	}
	if purged != 0 {
		t.Fatalf("проход при занятом ключе сверки очистил %d аккаунтов", purged)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("аккаунт очищен при занятом ключе сверки")
	}
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после частичного захвата пул удерживает %d соединений", acquired)
	}

	probe := connect(t, env.schema.dsn)
	if !advisoryTryLock(t, probe, spacedeletion.PurgeLockKey) {
		t.Fatal("ключ очистки не освобождён после успешного частичного освобождения")
	}
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)

	advisoryUnlock(t, holder, export.ReconcileLockKey)
	if got := env.mustPurgeDueAccounts(t); got != 1 {
		t.Fatalf("повторный проход очистил %d аккаунтов, ожидался 1", got)
	}
}

// TestAccountPurgeCancelledParentLeavesNoLocks проверяет отмену родителя:
// проход возвращает безопасную ошибку, не выполняет доменную работу и не
// оставляет advisory-блокировок или acquired-соединений.
func TestAccountPurgeCancelledParentLeavesNoLocks(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	env.excludeParticipant(t, state)
	env.setAccountDue(t, state.MemberAccount, env.clock.Now().Add(-time.Second))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	purged, err := env.purge.ProcessDue(ctx, discardLogger())
	if purged != 0 {
		t.Fatalf("отменённый проход очистил %d аккаунтов", purged)
	}
	if !errors.Is(err, accountpurge.ErrUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessDue err = %v, ожидалась ErrUnavailable с context.Canceled", err)
	}
	if !env.accountExists(t, state.MemberAccount) {
		t.Fatal("отменённый проход удалил аккаунт")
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
