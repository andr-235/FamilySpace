package spacedeletion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// Маркеры ниже синтетические: тест доказывает, что они не попадают в журнал
// ни через сообщение, ни через атрибут, ни через вложенную ошибку.
const (
	logSecretPassword = "password=synthetic-secret"
	logSecretDSN      = "postgres://user:token@db/familyspace"
	logSecretSpaceID  = "space_id=11111111-1111-1111-1111-111111111111"
	logSecretAccount  = "account_id=22222222-2222-2222-2222-222222222222"
	logSecretObject   = "object_key=exports/22222222/artifact.zip"
	logSecretToken    = "export_token=raw-token-value"
	logSecretS3Key    = "s3_secret_access_key=synthetic-s3-secret"
)

var logForbiddenMarkers = []string{
	"synthetic-secret", "token@db", "11111111-1111", "22222222-2222",
	"artifact.zip", "raw-token-value", "synthetic-s3-secret",
}

func newJSONLogCapture() (*slog.Logger, *logBuffer) {
	logs := &logBuffer{}
	return slog.New(slog.NewJSONHandler(logs, nil)), logs
}

func parseLogRecords(t *testing.T, logs *logBuffer) []map[string]any {
	t.Helper()
	records := make([]map[string]any, 0, 8)
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("запись журнала не разобрана: %v (%s)", err, line)
		}
		records = append(records, record)
	}
	return records
}

// waitForEventCount ждёт появления нужного числа записей: цикл пишет событие
// после взведения таймера, поэтому тест синхронизируется по журналу, а не по
// фиксированной задержке.
func waitForEventCount(t *testing.T, logs *logBuffer, event purgeEvent, want int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(harnessWatchdog)
	for {
		records := recordsWithEvent(parseLogRecords(t, logs), event)
		if len(records) >= want {
			return records
		}
		if time.Now().After(deadline) {
			t.Fatalf("событий %s = %d, ожидалось %d: %s", event, len(records), want, logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func recordsWithEvent(records []map[string]any, event purgeEvent) []map[string]any {
	out := make([]map[string]any, 0, 2)
	for _, record := range records {
		if record["event"] == string(event) {
			out = append(out, record)
		}
	}
	return out
}

func singleRecord(t *testing.T, records []map[string]any, event purgeEvent) map[string]any {
	t.Helper()
	matched := recordsWithEvent(records, event)
	if len(matched) != 1 {
		t.Fatalf("событий %s = %d, ожидалось 1: %v", event, len(matched), records)
	}
	return matched[0]
}

func assertAllowedLogFields(t *testing.T, record map[string]any, allowed ...string) {
	t.Helper()
	permitted := map[string]bool{"time": true, "level": true, "msg": true}
	for _, field := range allowed {
		permitted[field] = true
	}
	for field := range record {
		if !permitted[field] {
			t.Fatalf("событие %v содержит поле %q вне allowlist", record["event"], field)
		}
	}
}

func assertNoForbiddenLogData(t *testing.T, text string) {
	t.Helper()
	for _, marker := range logForbiddenMarkers {
		if strings.Contains(text, marker) {
			t.Fatalf("журнал содержит синтетический секрет или идентификатор %q: %s",
				marker, text)
		}
	}
	for _, field := range []string{`"space_id"`, `"account_id"`, `"membership_id"`,
		`"object_key"`, `"export_token"`, `"error"`} {
		if strings.Contains(text, field) {
			t.Fatalf("журнал содержит запрещённое поле %s: %s", field, text)
		}
	}
}

// TestPurgeEventDefinitionsAreClosed проверяет, что перечень событий и
// allowlist каждого события совпадают с design §10.1, а набор причин — с §10.2.
func TestPurgeEventDefinitionsAreClosed(t *testing.T) {
	t.Parallel()

	want := map[purgeEvent][]string{
		purgeEventPassStarted:      {"event", "component", "trigger", "attempt"},
		purgeEventPassFinished:     {"event", "component", "outcome", "purged", "failed", "transitioned", "duration_ms"},
		purgeEventPassSkipped:      {"event", "component", "outcome", "reason", "duration_ms"},
		purgeEventRetryScheduled:   {"event", "component", "attempt", "delay_ms", "reason"},
		purgeEventRetryExhausted:   {"event", "component", "attempts", "reason"},
		purgeEventPassIncomplete:   {"event", "component", "outcome", "purged", "failed", "transitioned", "duration_ms", "reason"},
		purgeEventSchedulerStopped: {"event", "component", "reason"},
	}
	if len(purgeEventFields) != len(want) {
		t.Fatalf("событий очистки = %d, ожидалось %d", len(purgeEventFields), len(want))
	}
	for event, fields := range want {
		allowed, ok := purgeEventFields[event]
		if !ok {
			t.Fatalf("событие %s отсутствует в закрытом перечне", event)
		}
		var got []string
		for field := range allowed {
			got = append(got, field)
		}
		sort.Strings(got)
		sorted := append([]string(nil), fields...)
		sort.Strings(sorted)
		if strings.Join(got, ",") != strings.Join(sorted, ",") {
			t.Fatalf("allowlist %s = %v, ожидалось %v", event, got, sorted)
		}
		if purgeEventMessages[event] == "" {
			t.Fatalf("у события %s нет безопасного сообщения", event)
		}
	}

	wantReasons := []string{
		"purge_lock_busy", "reconcile_lock_busy", "postgres_unavailable",
		"s3_unavailable", "pass_timeout", "partial_failure", "data_inconsistency",
		"context_cancelled", "advisory_acquire_failed", "advisory_acquire_unknown",
		"advisory_unlock_failed", "advisory_unlock_false",
		"advisory_connection_close_failed", "advisory_cleanup_budget_exhausted",
	}
	if len(purgeReasons) != len(wantReasons) {
		t.Fatalf("категорий reason = %d, ожидалось %d", len(purgeReasons), len(wantReasons))
	}
	for _, reason := range wantReasons {
		if sanitizeReason(reason) != reason {
			t.Fatalf("категория %q отсутствует в закрытом наборе", reason)
		}
	}
}

// TestPurgeEventAllowlistDropsForeignFields — негативный контроль: поле вне
// allowlist, группа и неизвестное событие не попадают в журнал.
func TestPurgeEventAllowlistDropsForeignFields(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	foreign := []slog.Attr{
		slog.String("space_id", logSecretSpaceID),
		slog.String("account_id", logSecretAccount),
		slog.String("object_key", logSecretObject),
		slog.String("export_token", logSecretToken),
		slog.String("error", logSecretDSN),
		slog.String("attempts", "3"), // attempts допустим только для retry_exhausted
		slog.Group("outcome", slog.String("space_id", logSecretSpaceID)),
	}
	emitPurgeEvent(logger, slog.LevelInfo, purgeEventPassFinished,
		append([]slog.Attr{
			slog.String("outcome", "no_work"),
			slog.Int("purged", 0),
			slog.Int("failed", 0),
			slog.Int("transitioned", 0),
			slog.Int64("duration_ms", 1),
		}, foreign...)...)
	emitPurgeEvent(logger, slog.LevelInfo, purgeEvent("запрещённое_событие"),
		slog.String("reason", "purge_lock_busy"))

	records := parseLogRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("записано %d событий, ожидалось одно известное: %v", len(records), records)
	}
	assertAllowedLogFields(t, records[0], "event", "component", "outcome", "purged",
		"failed", "transitioned", "duration_ms")
	assertNoForbiddenLogData(t, logs.String())
}

// TestPurgeEventRejectsUnknownReason — произвольная строка не становится
// причиной: неизвестное значение заменяется нейтральной категорией.
func TestPurgeEventRejectsUnknownReason(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	emitPurgeEvent(logger, slog.LevelWarn, purgeEventPassSkipped,
		slog.String("outcome", "skipped_purge_lock"),
		slog.String("reason", logSecretSpaceID),
		slog.Int64("duration_ms", 0),
	)
	record := singleRecord(t, parseLogRecords(t, logs), purgeEventPassSkipped)
	if record["reason"] != reasonPartialFailure {
		t.Fatalf("reason = %v, ожидалась нейтральная категория %q",
			record["reason"], reasonPartialFailure)
	}
	assertNoForbiddenLogData(t, logs.String())
}

// TestPassStartedEvent проверяет ровно одну запись начала прохода и значимый
// ноль attempt.
func TestPassStartedEvent(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	logPurgePassStarted(logger, TriggerStartup, 0)
	record := singleRecord(t, parseLogRecords(t, logs), purgeEventPassStarted)
	if record["level"] != "INFO" {
		t.Fatalf("уровень = %v, ожидался INFO", record["level"])
	}
	if record["trigger"] != "startup" || record["attempt"] != float64(0) {
		t.Fatalf("trigger/attempt = %v/%v", record["trigger"], record["attempt"])
	}
	if record["component"] != purgeComponent {
		t.Fatalf("component = %v", record["component"])
	}
	assertAllowedLogFields(t, record, "event", "component", "trigger", "attempt")
}

// TestPassTerminalEventsCoverAllOutcomes проверяет сопоставление девяти
// исходов, точные уровни и обязательные поля терминальных событий.
func TestPassTerminalEventsCoverAllOutcomes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		outcome    Outcome
		event      purgeEvent
		level      string
		wantReason bool
		counters   bool
	}{
		{OutcomeNoWork, purgeEventPassFinished, "INFO", false, true},
		{OutcomeSucceeded, purgeEventPassFinished, "INFO", false, true},
		{OutcomePartial, purgeEventPassIncomplete, "WARN", true, true},
		{OutcomeSkippedPurgeLock, purgeEventPassSkipped, "WARN", true, false},
		{OutcomeSkippedReconcileLock, purgeEventPassSkipped, "WARN", true, false},
		{OutcomeRetryableFailure, purgeEventPassIncomplete, "WARN", true, true},
		{OutcomeTimeout, purgeEventPassIncomplete, "WARN", true, true},
		{OutcomeCancelled, purgeEventPassIncomplete, "INFO", true, true},
		{OutcomePermanentFailure, purgeEventPassIncomplete, "WARN", true, true},
	}
	if len(cases) != 9 {
		t.Fatalf("проверено исходов = %d, ожидалось 9", len(cases))
	}
	for _, test := range cases {
		test := test
		t.Run(string(test.outcome), func(t *testing.T) {
			t.Parallel()
			logger, logs := newJSONLogCapture()
			logPurgePassTerminal(logger, PassResult{
				Outcome: test.outcome, Purged: 0, Failed: 1, Transitioned: 0,
				Duration: 250 * time.Millisecond,
			})
			records := parseLogRecords(t, logs)
			if len(records) != 1 {
				t.Fatalf("терминальных событий = %d, ожидалось 1: %v", len(records), records)
			}
			record := records[0]
			if record["event"] != string(test.event) {
				t.Fatalf("исход %s дал событие %v, ожидалось %s",
					test.outcome, record["event"], test.event)
			}
			if record["level"] != test.level {
				t.Fatalf("уровень %s = %v, ожидался %s", test.outcome, record["level"], test.level)
			}
			if _, ok := record["reason"]; ok != test.wantReason {
				t.Fatalf("наличие reason для %s = %v, ожидалось %v",
					test.outcome, ok, test.wantReason)
			}
			if _, ok := record["outcome"]; !ok {
				t.Fatalf("событие %s не содержит outcome", test.event)
			}
			_, hasPurged := record["purged"]
			_, hasFailed := record["failed"]
			_, hasTransitioned := record["transitioned"]
			if hasPurged != test.counters || hasFailed != test.counters ||
				hasTransitioned != test.counters {
				t.Fatalf("счётчики %s присутствуют не полностью: %v", test.event, record)
			}
			if record["duration_ms"] != float64(250) {
				t.Fatalf("duration_ms = %v, ожидалось 250", record["duration_ms"])
			}
			if test.counters {
				assertAllowedLogFields(t, record, "event", "component", "outcome",
					"purged", "failed", "transitioned", "duration_ms", "reason")
			} else {
				assertAllowedLogFields(t, record, "event", "component", "outcome",
					"reason", "duration_ms")
			}
		})
	}
}

// TestRetryAndSchedulerEventFields проверяет закрытые поля событий повторов и
// остановки планировщика.
func TestRetryAndSchedulerEventFields(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	logPurgeRetryScheduled(logger, 1, retryDelayFirst, PassResult{
		Outcome: OutcomeRetryableFailure, CleanupReason: reasonPostgresUnavailable,
	})
	logPurgeRetryExhausted(logger, maxRetryAttempts, PassResult{Outcome: OutcomePartial})
	logPurgeSchedulerStopped(logger)

	records := parseLogRecords(t, logs)
	scheduled := singleRecord(t, records, purgeEventRetryScheduled)
	if scheduled["level"] != "WARN" || scheduled["attempt"] != float64(1) ||
		scheduled["delay_ms"] != float64(15000) ||
		scheduled["reason"] != reasonPostgresUnavailable {
		t.Fatalf("retry_scheduled = %v", scheduled)
	}
	assertAllowedLogFields(t, scheduled, "event", "component", "attempt", "delay_ms", "reason")

	exhausted := singleRecord(t, records, purgeEventRetryExhausted)
	if exhausted["level"] != "WARN" || exhausted["attempts"] != float64(3) {
		t.Fatalf("retry_exhausted = %v", exhausted)
	}
	assertAllowedLogFields(t, exhausted, "event", "component", "attempts", "reason")

	stopped := singleRecord(t, records, purgeEventSchedulerStopped)
	if stopped["level"] != "INFO" || stopped["reason"] != reasonContextCancelled {
		t.Fatalf("scheduler_stopped = %v", stopped)
	}
	assertAllowedLogFields(t, stopped, "event", "component", "reason")
}

// TestSafePassReasonCategories проверяет, что типизированные ошибки дают
// утверждённые категории, а не текст ошибки.
func TestSafePassReasonCategories(t *testing.T) {
	t.Parallel()

	unlockErr := errors.New("unlock failed")
	cases := []struct {
		name   string
		result PassResult
		want   string
	}{
		{"purge lock", PassResult{Outcome: OutcomeSkippedPurgeLock}, reasonPurgeLockBusy},
		{"reconcile lock", PassResult{Outcome: OutcomeSkippedReconcileLock}, reasonReconcileLockBusy},
		{"timeout", PassResult{Outcome: OutcomeTimeout}, reasonPassTimeout},
		{"cancelled", PassResult{Outcome: OutcomeCancelled}, reasonContextCancelled},
		{"permanent", PassResult{Outcome: OutcomePermanentFailure}, reasonDataInconsistency},
		{"postgres", PassResult{
			Outcome: OutcomeRetryableFailure,
			Err:     unavailable(&pgconn.PgError{Code: "08006"}),
		}, reasonPostgresUnavailable},
		{"s3", PassResult{
			Outcome: OutcomeRetryableFailure,
			Err:     storageUnavailable(errors.New("отказ хранилища"), "перечисление объектов не выполнено"),
		}, reasonS3Unavailable},
		{"incomplete work", PassResult{
			Outcome: OutcomeRetryableFailure, Err: passContextError(errIncompleteWork),
		}, reasonPartialFailure},
		{"unlock false", PassResult{
			Outcome: OutcomeRetryableFailure, CleanupReason: reasonAdvisoryUnlockFalse,
			CleanupFailed: true,
		}, reasonAdvisoryUnlockFalse},
		{"unlock failed", PassResult{
			Outcome: OutcomePartial,
			Err:     (&LockReport{UnlockError: unlockErr, Reason: reasonAdvisoryUnlockFailed}).CleanupError(),
		}, reasonAdvisoryUnlockFailed},
		{"close failed", PassResult{
			Outcome: OutcomePartial,
			Err:     (&LockReport{CloseError: errors.New("close failed"), CloseReason: reasonAdvisoryConnectionCloseFailed}).CleanupError(),
		}, reasonAdvisoryConnectionCloseFailed},
		{"budget exhausted", PassResult{
			Outcome: OutcomeRetryableFailure,
			Err:     (&LockReport{BudgetExhausted: true, Reason: reasonAdvisoryCleanupBudgetExhausted}).CleanupError(),
		}, reasonAdvisoryCleanupBudgetExhausted},
		{"acquire unknown", PassResult{
			Outcome: OutcomeRetryableFailure, Err: adapterLockError(),
		}, reasonAdvisoryAcquireUnknown},
		{"postgres by structured reason", PassResult{
			Outcome: OutcomeRetryableFailure,
			Err: acquireFailureError(context.Background(), pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
				Err:     errors.New("pool closed"),
			}, LockReport{OK: true}),
		}, reasonPostgresUnavailable},
		{"proven acquire failure", PassResult{
			Outcome: OutcomeRetryableFailure,
			Err: acquireFailureError(context.Background(), pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     pgadvisory.ErrNoKeys,
			}, LockReport{OK: true}),
		}, reasonAdvisoryAcquireFailed},
		{"unrecognized", PassResult{Outcome: OutcomeRetryableFailure}, reasonPartialFailure},
	}
	for _, test := range cases {
		if got := safePassReason(test.result); got != test.want {
			t.Fatalf("%s: safePassReason = %q, ожидалось %q", test.name, got, test.want)
		}
	}
}

// TestSafePassReasonNeverLeaksRawText проверяет, что произвольная причина и
// ошибка с синтетическими секретами дают только категорию из закрытого набора.
func TestSafePassReasonNeverLeaksRawText(t *testing.T) {
	t.Parallel()

	secretErr := errors.New(strings.Join([]string{
		logSecretPassword, logSecretDSN, logSecretSpaceID, logSecretAccount,
		logSecretObject, logSecretToken, logSecretS3Key,
	}, " "))
	results := []PassResult{
		{Outcome: OutcomeRetryableFailure, Err: secretErr},
		{Outcome: OutcomePartial, Err: secretErr, CleanupReason: logSecretSpaceID,
			CleanupFailed: true},
		{Outcome: OutcomePermanentFailure, Err: secretErr},
		{Outcome: OutcomeTimeout, Err: secretErr},
	}
	for _, result := range results {
		reason := safePassReason(result)
		if _, ok := purgeReasons[reason]; !ok {
			t.Fatalf("safePassReason вернул категорию вне закрытого набора: %q", reason)
		}
	}
}

// TestProcessPassEmitsSingleEventPair проверяет ровно одно started и одно
// терминальное событие на проход при любом числе пространств.
func TestProcessPassEmitsSingleEventPair(t *testing.T) {
	t.Parallel()

	const spaces = 50
	pending := make([]string, 0, spaces)
	purging := make([]string, 0, spaces)
	for i := 0; i < spaces; i++ {
		id := fmt.Sprintf("space-%02d", i)
		pending = append(pending, id)
		purging = append(purging, id)
	}
	steps := &passSteps{
		pendingIDs: func(context.Context) ([]string, error) { return pending, nil },
		purgingIDs: func(context.Context) ([]string, error) { return purging, nil },
		transition: func(context.Context, string) (bool, error) { return true, nil },
		purge: func(context.Context, string) (bool, error) {
			return false, storageUnavailable(errors.New("отказ S3"), "удаление объекта не выполнено")
		},
	}
	logger, logs := newJSONLogCapture()
	service := acquiredService(pgadvisory.ReleaseReport{OK: true}, steps, 0)

	for i := 0; i < 100; i++ {
		service.signalPurgeNeeded()
	}
	result := service.processPass(context.Background(), TriggerWake, 0, logger)
	if result.Outcome != OutcomeRetryableFailure || result.Failed != spaces {
		t.Fatalf("результат = %s/%d, ожидалось retryable_failure/%d",
			result.Outcome, result.Failed, spaces)
	}

	records := parseLogRecords(t, logs)
	if len(records) != 2 {
		t.Fatalf("записей журнала = %d, ожидалось 2 без событий по пространствам: %v",
			len(records), records)
	}
	if got := recordsWithEvent(records, purgeEventPassStarted); len(got) != 1 {
		t.Fatalf("started = %d, ожидалось 1", len(got))
	}
	terminal := 0
	for _, event := range []purgeEvent{purgeEventPassFinished, purgeEventPassSkipped, purgeEventPassIncomplete} {
		terminal += len(recordsWithEvent(records, event))
	}
	if terminal != 1 {
		t.Fatalf("терминальных событий = %d, ожидалось 1: %v", terminal, records)
	}
	incomplete := singleRecord(t, records, purgeEventPassIncomplete)
	if incomplete["failed"] != float64(spaces) || incomplete["reason"] != reasonS3Unavailable {
		t.Fatalf("incomplete = %v", incomplete)
	}
	assertNoForbiddenLogData(t, logs.String())
}

// TestDiagnosticRecordsBoundedPerPass проверяет частотную границу: 12 проходов
// в час дают ровно 12 пар событий независимо от числа сигналов и пространств.
func TestDiagnosticRecordsBoundedPerPass(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	service := acquiredService(pgadvisory.ReleaseReport{OK: true}, idleSteps(), 0)
	for i := 0; i < 12; i++ {
		for j := 0; j < 50; j++ {
			service.signalPurgeNeeded()
		}
		service.processPass(context.Background(), TriggerTick, 0, logger)
	}

	records := parseLogRecords(t, logs)
	if len(records) != 24 {
		t.Fatalf("записей за 12 проходов = %d, ожидалось 24: %v", len(records), records)
	}
	if got := len(recordsWithEvent(records, purgeEventPassStarted)); got != 12 {
		t.Fatalf("started = %d, ожидалось 12", got)
	}
	if got := len(recordsWithEvent(records, purgeEventPassFinished)); got != 12 {
		t.Fatalf("finished = %d, ожидалось 12", got)
	}
	assertNoForbiddenLogData(t, logs.String())
}

// TestProcessDueDoesNotDuplicateEvents — совместимая обёртка не добавляет
// вторую пару событий.
func TestProcessDueDoesNotDuplicateEvents(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	service := acquiredService(pgadvisory.ReleaseReport{OK: true}, idleSteps(), 0)
	if purged, err := service.ProcessDue(context.Background(), logger); err != nil || purged != 0 {
		t.Fatalf("ProcessDue = (%d, %v)", purged, err)
	}
	records := parseLogRecords(t, logs)
	if len(records) != 2 {
		t.Fatalf("записей ProcessDue = %d, ожидалось 2: %v", len(records), records)
	}
	if len(recordsWithEvent(records, purgeEventPassStarted)) != 1 ||
		len(recordsWithEvent(records, purgeEventPassFinished)) != 1 {
		t.Fatalf("ProcessDue продублировал события: %v", records)
	}
}

// orderHandler фиксирует, были ли освобождены advisory-блокировки в момент
// записи события: журнал не должен блокировать cleanup.
type orderHandler struct {
	json     slog.Handler
	released *atomic.Bool
	mu       sync.Mutex
	order    map[string]bool
}

func (h *orderHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *orderHandler) Handle(ctx context.Context, record slog.Record) error {
	event := ""
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == "event" {
			event = attr.Value.String()
			return false
		}
		return true
	})
	h.mu.Lock()
	h.order[event] = h.released.Load()
	h.mu.Unlock()
	return h.json.Handle(ctx, record)
}

func (h *orderHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *orderHandler) WithGroup(string) slog.Handler      { return h }

func (h *orderHandler) releasedAt(event purgeEvent) (bool, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	value, ok := h.order[string(event)]
	return value, ok
}

// TestDiagnosticsDoNotHoldAdvisoryLocks доказывает, что терминальное событие
// пишется после терминального освобождения блокировок Guard.
func TestDiagnosticsDoNotHoldAdvisoryLocks(t *testing.T) {
	t.Parallel()

	released := &atomic.Bool{}
	release := func() pgadvisory.ReleaseReport {
		released.Store(true)
		return pgadvisory.ReleaseReport{OK: true}
	}
	service := newPassTestService(
		pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired}, release, idleSteps(), 0)

	var logs logBuffer
	handler := &orderHandler{
		json:     slog.NewJSONHandler(&logs, nil),
		released: released,
		order:    map[string]bool{},
	}
	service.processPass(context.Background(), TriggerTick, 0, slog.New(handler))

	if atStart, ok := handler.releasedAt(purgeEventPassStarted); !ok || atStart {
		t.Fatalf("started записан после освобождения блокировок: %v/%v", atStart, ok)
	}
	if atFinish, ok := handler.releasedAt(purgeEventPassFinished); !ok || !atFinish {
		t.Fatalf("терминальное событие записано до освобождения блокировок: %v/%v",
			atFinish, ok)
	}
}

// TestRunRetryEventsFollowTimerAndStopOnce проверяет, что retry_scheduled
// появляется только вместе с фактическим взведением таймера, а
// scheduler_stopped пишется ровно один раз.
func TestRunRetryEventsFollowTimerAndStopOnce(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	passes := atomic.Int32{}
	h := startLoop(t, logger, func(loopCall) PassResult {
		if passes.Add(1) == 1 {
			return PassResult{Outcome: OutcomeRetryableFailure, Err: storageUnavailable(
				errors.New("отказ S3"), "перечисление объектов не выполнено")}
		}
		return PassResult{Outcome: OutcomeNoWork}
	})

	h.nextCall()
	if delay := h.nextArm(); delay != retryDelayFirst {
		t.Fatalf("первый повтор через %s", delay)
	}
	scheduled := waitForEventCount(t, logs, purgeEventRetryScheduled, 1)
	if len(scheduled) != 1 {
		t.Fatalf("retry_scheduled = %d, ожидалось 1: %v", len(scheduled), scheduled)
	}
	if scheduled[0]["attempt"] != float64(1) || scheduled[0]["delay_ms"] != float64(15000) ||
		scheduled[0]["reason"] != reasonS3Unavailable {
		t.Fatalf("retry_scheduled = %v", scheduled[0])
	}

	// Тик в Backoff снимает таймер и выполняет обычный чистый проход: новый
	// retry_scheduled не появляется.
	h.timers.fireTick()
	if call := h.nextCall(); call.trigger != TriggerTick {
		t.Fatalf("после тика получен %s", call.trigger)
	}
	h.expectNoArm()
	if got := len(recordsWithEvent(parseLogRecords(t, logs), purgeEventRetryScheduled)); got != 1 {
		t.Fatalf("retry_scheduled после чистого прохода = %d, ожидалось 1", got)
	}

	h.cancel()
	h.waitDone()
	records := parseLogRecords(t, logs)
	if got := len(recordsWithEvent(records, purgeEventSchedulerStopped)); got != 1 {
		t.Fatalf("scheduler_stopped = %d, ожидалось 1: %v", got, records)
	}
	stopped := singleRecord(t, records, purgeEventSchedulerStopped)
	if stopped["level"] != "INFO" || stopped["reason"] != reasonContextCancelled {
		t.Fatalf("scheduler_stopped = %v", stopped)
	}
}

// TestRunCancelledHasNoRetryAndSingleStop проверяет, что отмена контекста не
// создаёт retry-событий, а Run пишет одно событие остановки.
func TestRunCancelledHasNoRetryAndSingleStop(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h := startLoop(t, logger, func(loopCall) PassResult {
		once.Do(func() { close(entered) })
		<-release
		return PassResult{Outcome: OutcomeCancelled, Err: passContextError(context.Canceled)}
	})
	h.nextCall()
	<-entered
	// Контекст завершается до возврата прохода: событие остановки относится
	// к ctx.Done, а не к синтетическому исходу.
	h.cancel()
	close(release)
	h.waitDone()

	records := parseLogRecords(t, logs)
	if got := len(recordsWithEvent(records, purgeEventRetryScheduled)); got != 0 {
		t.Fatalf("cancelled создал retry_scheduled: %v", records)
	}
	if got := len(recordsWithEvent(records, purgeEventRetryExhausted)); got != 0 {
		t.Fatalf("cancelled создал retry_exhausted: %v", records)
	}
	if got := len(recordsWithEvent(records, purgeEventSchedulerStopped)); got != 1 {
		t.Fatalf("scheduler_stopped = %d, ожидалось 1: %v", got, records)
	}
}

// TestRunAlreadyCancelledEmitsSchedulerStopped проверяет контракт «одно
// событие на запуск Run» и для раннего выхода с завершённым контекстом.
func TestRunAlreadyCancelledEmitsSchedulerStopped(t *testing.T) {
	t.Parallel()

	logger, logs := newJSONLogCapture()
	service := NewWithOptions(nil, nil, time.Now, Options{Interval: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	service.Run(ctx, logger)

	records := parseLogRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("записей = %d, ожидалось одно событие остановки: %v", len(records), records)
	}
	if got := len(recordsWithEvent(records, purgeEventSchedulerStopped)); got != 1 {
		t.Fatalf("scheduler_stopped = %d, ожидалось 1: %v", got, records)
	}
	if got := len(recordsWithEvent(records, purgeEventPassStarted)); got != 0 {
		t.Fatalf("ранний выход начал проход: %v", records)
	}
}

// TestProcessPassKeepsPrimaryErrorAndHidesRawText проверяет, что при
// совмещении ошибки домена, unlock, Close и исчерпания cleanup-бюджета
// сохраняется первичная ошибка, а журнал содержит только категории.
func TestProcessPassKeepsPrimaryErrorAndHidesRawText(t *testing.T) {
	t.Parallel()

	primary := storageUnavailable(errors.New(logSecretS3Key), "удаление объекта не выполнено")
	steps := purgingSteps("space-hidden", func(context.Context, string) (bool, error) {
		return false, primary
	})
	report := pgadvisory.ReleaseReport{
		FailedKey:       PurgeLockKey,
		HasFailedKey:    true,
		UnlockError:     errors.New(logSecretPassword),
		CloseError:      errors.New(logSecretDSN),
		Excluded:        true,
		BudgetExhausted: true,
		Reason:          pgadvisory.ReasonAdvisoryUnlockFailed,
		CloseReason:     pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}
	logger, logs := newJSONLogCapture()
	service := acquiredService(report, steps, 0)
	result := service.processPass(context.Background(), TriggerTick, 0, logger)

	if !result.CleanupFailed || result.CleanupReason != reasonAdvisoryUnlockFailed {
		t.Fatalf("cleanup = %v/%q", result.CleanupFailed, result.CleanupReason)
	}
	if !errors.Is(result.ResultError(), errStorageUnavailable) {
		t.Fatalf("первичная ошибка потеряна: %v", result.ResultError())
	}
	// Причины cleanup сохраняются раздельно существующим контрактом отчёта и
	// не перезаписывают первичную ошибку прохода.
	cleanupErr := lockReportFromRelease(report).CleanupError()
	if !errors.Is(cleanupErr, pgadvisory.ErrUnlockFailed) ||
		!errors.Is(cleanupErr, pgadvisory.ErrCleanupBudgetExhausted) ||
		!errors.Is(cleanupErr, pgadvisory.ErrCloseFailed) {
		t.Fatalf("cleanup-причины не сохранены раздельно: %v", cleanupErr)
	}
	incomplete := singleRecord(t, parseLogRecords(t, logs), purgeEventPassIncomplete)
	if incomplete["reason"] != reasonS3Unavailable {
		t.Fatalf("reason = %v, ожидалась первичная категория %q",
			incomplete["reason"], reasonS3Unavailable)
	}
	assertNoForbiddenLogData(t, logs.String())
}
