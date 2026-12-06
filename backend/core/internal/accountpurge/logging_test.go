package accountpurge

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// safeLogBuffer — потокобезопасный приёмник: Run пишет из своей горутины, тест
// читает записи параллельно.
type safeLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestAccountPurgeReasonCategories проверяет закрытые безопасные категории:
// текст ошибки в причину не попадает.
func TestAccountPurgeReasonCategories(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"cancel", context.Canceled, "context_cancelled"},
		{"deadline", context.DeadlineExceeded, "pass_timeout"},
		{"unlock false", pgadvisory.ErrUnlockFalse, "advisory_unlock_false"},
		{"unlock failed", pgadvisory.ErrUnlockFailed, "advisory_unlock_failed"},
		{"budget", pgadvisory.ErrCleanupBudgetExhausted, "advisory_cleanup_budget_exhausted"},
		{"close", pgadvisory.ErrCloseFailed, "advisory_connection_close_failed"},
		{"lock management", errLockManagement, "advisory_acquire_unknown"},
		{"other", errors.New("postgres://user:token@db/familyspace"), "partial_failure"},
	}
	for _, test := range cases {
		if got := accountpurgeReason(test.err); got != test.want {
			t.Fatalf("%s: accountpurgeReason = %q, ожидалось %q", test.name, got, test.want)
		}
	}
}

// TestAccountPurgeLogHidesRawErrorsAndIdentifiers проверяет безопасную запись:
// причина — категория, идентификатор аккаунта и текст ошибки отсутствуют.
func TestAccountPurgeLogHidesRawErrorsAndIdentifiers(t *testing.T) {
	t.Parallel()

	const (
		secret  = "password=synthetic-secret"
		account = "account_id=22222222-2222-2222-2222-222222222222"
	)
	var logged bytes.Buffer
	err := errors.Join(pgadvisory.ErrUnlockFailed, errors.New(secret+" "+account))
	logSafe(slog.New(slog.NewTextHandler(&logged, nil)), "проход не выполнен",
		accountpurgeReason(err))

	if got := logged.String(); !strings.Contains(got, `reason=advisory_unlock_failed`) {
		t.Fatalf("журнал не содержит безопасную категорию: %s", got)
	}
	for _, marker := range []string{secret, "token@db", "account_id", "22222222-2222"} {
		if strings.Contains(logged.String(), marker) {
			t.Fatalf("журнал содержит синтетический секрет или идентификатор %q: %s",
				marker, logged.String())
		}
	}
}

// TestProcessDueWritesNoPerAccountRecords — идентификаторы отдельных аккаунтов
// не журналируются: сводка пишется один раз в Run, а не на аккаунт.
func TestProcessDueWritesNoPerAccountRecords(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logged, nil))
	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID, "33333333-3333-3333-3333-333333333333"},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(acquiredResult(), release.release, steps).ProcessDue(context.Background(), logger)
	if err != nil || purged != 2 {
		t.Fatalf("ProcessDue = (%d, %v), ожидалось (2, nil)", purged, err)
	}
	if got := strings.TrimSpace(logged.String()); got != "" {
		t.Fatalf("ProcessDue записал события по отдельным аккаунтам: %s", got)
	}
}

// TestRunWritesSafeReasonWithoutRawError проверяет фактический путь Run:
// причина — закрытая категория, сырой текст ошибки и идентификатор аккаунта
// отсутствуют. Мутация «вернуть logWarn с err.Error()» обязана ломать этот тест.
func TestRunWritesSafeReasonWithoutRawError(t *testing.T) {
	t.Parallel()

	const (
		secret  = "password=synthetic-secret"
		account = "account_id=22222222-2222-2222-2222-222222222222"
	)
	failed := make(chan struct{})
	steps := &passSteps{
		due: func(context.Context) ([]string, error) {
			return []string{testAccountID}, nil
		},
		purge: func(context.Context, string) (bool, error) {
			defer close(failed)
			return false, errors.Join(pgadvisory.ErrUnlockFailed,
				errors.New(secret+" "+account))
		},
	}
	service := testService(acquiredResult(), (&fakeRelease{
		report: pgadvisory.ReleaseReport{OK: true},
	}).release, steps)
	service.options.Interval = time.Hour

	var logs safeLogBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Run(ctx, logger)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	select {
	case <-failed:
	case <-time.After(5 * time.Second):
		t.Fatal("первый проход Run не выполнился")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "advisory_unlock_failed") {
		if time.Now().After(deadline) {
			t.Fatalf("Run не записал безопасную причину: %s", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, marker := range []string{secret, "account_id", "22222222-2222", `"error"`} {
		if strings.Contains(logs.String(), marker) {
			t.Fatalf("Run записал %q: %s", marker, logs.String())
		}
	}
}
