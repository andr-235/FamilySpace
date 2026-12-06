//go:build integration

package integration

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// technicalAuditEvents — имена диагностических событий очистки. Они не должны
// попадать в audit_events: это техническая диагностика, а не административное
// событие доступа (design §10.3).
var technicalAuditEvents = []string{
	"space_purge_pass_started",
	"space_purge_pass_finished",
	"space_purge_pass_skipped",
	"space_purge_retry_scheduled",
	"space_purge_retry_exhausted",
	"space_purge_incomplete",
	"space_purge_scheduler_stopped",
}

func assertNoTechnicalAuditEvents(t *testing.T, env *setupEnvironment) {
	t.Helper()
	var count int
	err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM audit_events
		WHERE event = ANY($1)`, technicalAuditEvents).Scan(&count)
	if err != nil {
		t.Fatalf("не удалось прочитать audit_events: %v", err)
	}
	if count != 0 {
		t.Fatalf("техническая диагностика попала в audit_events: %d записей", count)
	}
}

// TestSpacePurgeDiagnosticsDoNotWriteAuditEvents проверяет на реальных
// PostgreSQL и SeaweedFS, что диагностические проходы очистки не создают
// записей audit_events. Доменное событие space_purge_started пишет только
// подтверждённый переход, а технические события идут исключительно в журнал.
func TestSpacePurgeDiagnosticsDoNotWriteAuditEvents(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)
	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)

	// Доменный путь: подтверждённый переход фиксирует ровно одно событие.
	transitioned, err := env.deletions.CheckDue(testContext(t), state.SpaceID)
	if err != nil || !transitioned {
		t.Fatalf("CheckDue = (%v, %v), ожидался подтверждённый переход", transitioned, err)
	}
	if got := env.countRowsEvent(t, "space_purge_started", state.SpaceID); got != 1 {
		t.Fatalf("доменных событий space_purge_started = %d, ожидалось 1", got)
	}
	assertNoTechnicalAuditEvents(t, env)

	// Диагностический проход по занятой блокировке: пишется пара событий, но
	// audit_events не меняется.
	probe := connect(t, env.schema.dsn)
	advisoryLock(t, probe, spacedeletion.PurgeLockKey)
	var skippedLogs syncBuffer
	skippedLogger := slog.New(slog.NewJSONHandler(&skippedLogs, nil))
	purged, err := env.deletions.ProcessDue(testContext(t), skippedLogger)
	advisoryUnlock(t, probe, spacedeletion.PurgeLockKey)
	if err != nil || purged != 0 {
		t.Fatalf("проход по занятой блокировке = (%d, %v)", purged, err)
	}
	if got := env.countRowsEvent(t, "space_purge_started", state.SpaceID); got != 1 {
		t.Fatalf("пропуск прохода изменил audit_events: space_purge_started = %d", got)
	}
	assertNoTechnicalAuditEvents(t, env)
	logged := skippedLogs.String()
	if got := strings.Count(logged, `"event":"space_purge_pass_started"`); got != 1 {
		t.Fatalf("started-событий = %d, ожидалось 1: %s", got, logged)
	}
	if got := strings.Count(logged, `"event":"space_purge_pass_skipped"`); got != 1 {
		t.Fatalf("skipped-событий = %d, ожидалось 1: %s", got, logged)
	}
	if !strings.Contains(logged, `"reason":"purge_lock_busy"`) {
		t.Fatalf("событие пропуска без безопасной причины: %s", logged)
	}

	// Полный проход завершает доменную очистку: строки аудита пространства
	// удаляются существующим поведением, технических записей не появляется.
	var purgeLogs syncBuffer
	purgeLogger := slog.New(slog.NewJSONHandler(&purgeLogs, nil))
	purged, err = env.deletions.ProcessDue(testContext(t), purgeLogger)
	if err != nil || purged != 1 {
		t.Fatalf("полный проход = (%d, %v), ожидалось (1, nil): %s", purged, err, purgeLogs.String())
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purged" {
		t.Fatalf("состояние после прохода %q, ожидалось purged", got)
	}
	if got := env.countRowsEvent(t, "space_purge_started", state.SpaceID); got != 0 {
		t.Fatalf("после очистки осталось %d доменных событий", got)
	}
	assertNoTechnicalAuditEvents(t, env)
}
