package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// fakeRelease считает вызовы терминального освобождения и возвращает заранее
// заданный отчёт. Он не имитирует серверное поведение PostgreSQL и существует
// только для проверки адаптера.
type fakeRelease struct {
	report pgadvisory.ReleaseReport
	calls  int
}

func (f *fakeRelease) release() pgadvisory.ReleaseReport {
	f.calls++
	return f.report
}

func serviceWithAcquire(result pgadvisory.AcquireResult, release lockRelease) *Service {
	return &Service{
		acquireGuard: func(context.Context) (pgadvisory.AcquireResult, lockRelease) {
			return result, release
		},
	}
}

func acquiredResult() pgadvisory.AcquireResult {
	return pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired}
}

func TestPassLockKeysOrder(t *testing.T) {
	t.Parallel()

	want := []int64{PurgeLockKey, export.ReconcileLockKey}
	got := passLockKeys()
	if len(got) != len(want) {
		t.Fatalf("ключей %d, ожидалось %d: %v", len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("порядок ключей = %v, ожидался %v", got, want)
		}
	}
}

func TestLockPassAcquireAcquired(t *testing.T) {
	t.Parallel()

	fake := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	capture := serviceWithAcquire(acquiredResult(), fake.release).
		lockPass(context.Background())

	if !capture.acquired {
		t.Fatal("успешный захват не отмечен acquired")
	}
	if capture.err != nil {
		t.Fatalf("err = %v, ожидался nil", capture.err)
	}
	if capture.release == nil {
		t.Fatal("release не задан для успешного захвата")
	}
	report := capture.release()
	if !report.OK {
		t.Fatalf("LockReport = %+v, ожидался OK", report)
	}
	if fake.calls != 1 {
		t.Fatalf("Release вызван %d раз, ожидался 1", fake.calls)
	}
}

func TestLockPassAcquireAcquiredWithoutGuardRejected(t *testing.T) {
	t.Parallel()

	capture := serviceWithAcquire(acquiredResult(), nil).
		lockPass(context.Background())

	if capture.acquired {
		t.Fatal("AcquireAcquired без Guard объявлен успешным захватом")
	}
	if capture.err == nil || !errors.Is(capture.err, ErrUnavailable) {
		t.Fatalf("err = %v, ожидалась безопасная ошибка", capture.err)
	}
	if !errors.Is(capture.err, errLockManagement) {
		t.Fatalf("err = %v, потеряна причина управления блокировками", capture.err)
	}
}

func TestLockPassBusyOutcomes(t *testing.T) {
	t.Parallel()

	unlockFailed := pgadvisory.ReleaseReport{
		FailedKey:    PurgeLockKey,
		HasFailedKey: true,
		UnlockError:  errors.New("unlock failed"),
		Excluded:     true,
		Reason:       pgadvisory.ReasonAdvisoryUnlockFailed,
	}

	tests := []struct {
		name        string
		result      pgadvisory.AcquireResult
		release     lockRelease
		wantOutcome Outcome
		wantErr     bool
		wantClean   bool
		wantReason  string
	}{
		{
			name: "первый ключ занят",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     PurgeLockKey,
				HasKey:  true,
			},
			wantOutcome: OutcomeSkippedPurgeLock,
		},
		{
			name: "второй ключ занят, частичное освобождение успешно",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &pgadvisory.ReleaseReport{OK: true},
			},
			wantOutcome: OutcomeSkippedReconcileLock,
			wantClean:   true,
		},
		{
			name: "второй ключ занят, освобождение неуспешно",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &unlockFailed,
				Err:     unlockFailed.Err(),
				Reason:  unlockFailed.Reason,
			},
			wantErr:    true,
			wantClean:  true,
			wantReason: "advisory_unlock_failed",
		},
		{
			name: "Busy=true при AcquireFailed не является пропуском",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     PurgeLockKey,
				HasKey:  true,
				Err:     errors.New("unknown"),
				Reason:  pgadvisory.ReasonAdvisoryAcquireUnknown,
			},
			wantErr: true,
		},
		{
			name: "Busy без ключа не даёт ложного пропуска",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
			},
			wantErr: true,
		},
		{
			name: "Busy с неизвестным ключом не даёт ложного пропуска",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     42,
				HasKey:  true,
			},
			wantErr: true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			capture := serviceWithAcquire(test.result, test.release).
				lockPass(context.Background())

			if capture.acquired {
				t.Fatal("занятость/ошибка объявлена успешным захватом")
			}
			if test.wantErr {
				if capture.err == nil || !errors.Is(capture.err, ErrUnavailable) {
					t.Fatalf("err = %v, ожидалась безопасная ошибка", capture.err)
				}
				if capture.outcome != "" {
					t.Fatalf("outcome = %q, ошибка не должна превращаться в пропуск", capture.outcome)
				}
				return
			}
			if capture.err != nil {
				t.Fatalf("err = %v, ожидался пропуск", capture.err)
			}
			if capture.outcome != test.wantOutcome {
				t.Fatalf("outcome = %q, ожидался %q", capture.outcome, test.wantOutcome)
			}
			if capture.hasReport != test.wantClean {
				t.Fatalf("hasReport = %t, ожидалось %t", capture.hasReport, test.wantClean)
			}
			if test.wantReason != "" {
				if got := cleanupReason(capture.report); got != test.wantReason {
					t.Fatalf("cleanupReason = %q, ожидалось %q", got, test.wantReason)
				}
			}
		})
	}
}

func TestLockPassAcquireFailures(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("close failed")
	pgErr := &pgconn.PgError{Code: "08006"}

	tests := []struct {
		name       string
		result     pgadvisory.AcquireResult
		wantReason string
		wantClose  bool
		wantBudget bool
	}{
		{
			name: "ошибка получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     pgErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantReason: "postgres_unavailable",
		},
		{
			name: "ошибка проверки остатков",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          errors.New("residual check failed"),
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantReason: "advisory_acquire_unknown",
		},
		{
			name: "ошибка первого захвата",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireUnknown,
				Err:     errors.New("acquire failed"),
				Key:     PurgeLockKey,
				HasKey:  true,
				Reason:  pgadvisory.ReasonAdvisoryAcquireUnknown,
			},
			wantReason: "advisory_acquire_unknown",
		},
		{
			name: "неизвестный второй захват без Reason",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireUnknown,
				Err:     errors.New("acquire failed"),
				Key:     export.ReconcileLockKey,
				HasKey:  true,
			},
			wantReason: "advisory_acquire_unknown",
		},
		{
			name: "неизвестный захват без Reason и Err",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireUnknown,
			},
			wantReason: "advisory_acquire_unknown",
		},
		{
			name: "ошибка Close при неизвестном захвате",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          errors.New("acquire failed"),
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantReason: "advisory_acquire_unknown",
			wantClose:  true,
		},
		{
			name: "исчерпание бюджета при неуспешном захвате",
			result: pgadvisory.AcquireResult{
				Outcome:         pgadvisory.AcquireFailed,
				Err:             pgadvisory.ErrCleanupBudgetExhausted,
				BudgetExhausted: true,
			},
			wantReason: "advisory_acquire_unknown",
			wantBudget: true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			capture := serviceWithAcquire(test.result, nil).
				lockPass(context.Background())

			if capture.acquired {
				t.Fatal("неуспешный захват объявлен acquired")
			}
			if capture.err == nil || !errors.Is(capture.err, ErrUnavailable) {
				t.Fatalf("err = %v, ожидалась безопасная ошибка", capture.err)
			}
			if capture.outcome != "" {
				t.Fatalf("outcome = %q, ошибка не должна превращаться в пропуск", capture.outcome)
			}
			if got := lockCaptureReason(context.Background(), capture.reason, capture.err); got != test.wantReason {
				t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.wantReason)
			}
			if test.wantClose {
				if !capture.hasReport || capture.report.CloseError == nil {
					t.Fatalf("отчёт = %+v, ошибка Close потеряна", capture.report)
				}
				if !errors.Is(capture.err, pgadvisory.ErrCloseFailed) {
					t.Fatalf("err = %v, потеряна ErrCloseFailed", capture.err)
				}
			}
			if test.wantBudget {
				if !capture.hasReport || !capture.report.BudgetExhausted {
					t.Fatalf("отчёт = %+v, исчерпание бюджета потеряно", capture.report)
				}
				if !errors.Is(capture.err, pgadvisory.ErrCleanupBudgetExhausted) {
					t.Fatalf("err = %v, потеряна ErrCleanupBudgetExhausted", capture.err)
				}
			}
		})
	}
}

func TestLockPassCancellationBetweenCaptures(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireUnknown,
		Key:     PurgeLockKey,
		HasKey:  true,
		Err:     context.Canceled,
	}
	capture := serviceWithAcquire(result, nil).lockPass(ctx)

	if capture.acquired {
		t.Fatal("отмена между захватами объявлена успешным захватом")
	}
	if capture.err == nil {
		t.Fatal("отмена между захватами не вернула ошибку")
	}
	if got := lockCaptureReason(ctx, capture.reason, capture.err); got != "context_cancelled" {
		t.Fatalf("lockCaptureReason = %q, ожидалось context_cancelled", got)
	}
}

func TestLockReportConversion(t *testing.T) {
	t.Parallel()

	unlockErr := errors.New("unlock failed")
	closeErr := errors.New("close failed")

	tests := []struct {
		name          string
		report        pgadvisory.ReleaseReport
		wantReason    string
		wantClose     string
		wantSentinels []error
		wantPrimary   error
	}{
		{
			name:       "успешное освобождение",
			report:     pgadvisory.ReleaseReport{OK: true},
			wantReason: "",
		},
		{
			name:          "unlock=false",
			report:        pgadvisory.ReleaseReport{UnlockFalse: true, FailedKey: PurgeLockKey, HasFailedKey: true, Excluded: true, Reason: pgadvisory.ReasonAdvisoryUnlockFalse},
			wantReason:    "advisory_unlock_false",
			wantSentinels: []error{pgadvisory.ErrUnlockFalse},
		},
		{
			name:          "ошибка unlock",
			report:        pgadvisory.ReleaseReport{UnlockError: unlockErr, FailedKey: PurgeLockKey, HasFailedKey: true, Excluded: true, Reason: pgadvisory.ReasonAdvisoryUnlockFailed},
			wantReason:    "advisory_unlock_failed",
			wantSentinels: []error{pgadvisory.ErrUnlockFailed},
			wantPrimary:   unlockErr,
		},
		{
			name:          "ошибка Close",
			report:        pgadvisory.ReleaseReport{CloseError: closeErr, Excluded: true, CloseReason: pgadvisory.ReasonAdvisoryConnectionCloseFailed},
			wantReason:    "advisory_connection_close_failed",
			wantClose:     "advisory_connection_close_failed",
			wantSentinels: []error{pgadvisory.ErrCloseFailed},
			wantPrimary:   closeErr,
		},
		{
			name:          "исчерпание бюджета",
			report:        pgadvisory.ReleaseReport{BudgetExhausted: true, Excluded: true, Reason: pgadvisory.ReasonAdvisoryCleanupBudgetExhausted},
			wantReason:    "advisory_cleanup_budget_exhausted",
			wantSentinels: []error{pgadvisory.ErrCleanupBudgetExhausted},
		},
		{
			name: "одновременные ошибка unlock и Close",
			report: pgadvisory.ReleaseReport{
				UnlockError: unlockErr,
				CloseError:  closeErr,
				Excluded:    true,
				Reason:      pgadvisory.ReasonAdvisoryUnlockFailed,
				CloseReason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
			},
			wantReason:    "advisory_unlock_failed",
			wantClose:     "advisory_connection_close_failed",
			wantSentinels: []error{pgadvisory.ErrUnlockFailed, pgadvisory.ErrCloseFailed},
			wantPrimary:   unlockErr,
		},
		{
			name: "ошибка unlock, исчерпание и ошибка Close",
			report: pgadvisory.ReleaseReport{
				UnlockError:     unlockErr,
				CloseError:      closeErr,
				Excluded:        true,
				BudgetExhausted: true,
				Reason:          pgadvisory.ReasonAdvisoryUnlockFailed,
				CloseReason:     pgadvisory.ReasonAdvisoryConnectionCloseFailed,
			},
			wantReason: "advisory_unlock_failed",
			wantClose:  "advisory_connection_close_failed",
			wantSentinels: []error{
				pgadvisory.ErrUnlockFailed,
				pgadvisory.ErrCleanupBudgetExhausted,
				pgadvisory.ErrCloseFailed,
			},
			wantPrimary: unlockErr,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := lockReportFromRelease(test.report)
			if report.OK != test.report.OK {
				t.Fatalf("OK = %t, ожидалось %t", report.OK, test.report.OK)
			}
			if got := cleanupReason(report); got != test.wantReason {
				t.Fatalf("cleanupReason = %q, ожидалось %q", got, test.wantReason)
			}
			if report.CloseReason != test.wantClose {
				t.Fatalf("CloseReason = %q, ожидалось %q", report.CloseReason, test.wantClose)
			}

			err := report.CleanupError()
			if test.wantReason == "" {
				if err != nil {
					t.Fatalf("CleanupError = %v, ожидался nil", err)
				}
				return
			}
			if err == nil || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("CleanupError = %v, ожидалась ErrUnavailable", err)
			}
			for _, sentinel := range test.wantSentinels {
				if !errors.Is(err, sentinel) {
					t.Fatalf("CleanupError = %v, потеряна причина %v", err, sentinel)
				}
			}
			if test.wantPrimary != nil && !errors.Is(err, test.wantPrimary) {
				t.Fatalf("CleanupError = %v, потеряна исходная причина", err)
			}
			if test.wantClose != "" && !errors.Is(err, pgadvisory.ErrCloseFailed) {
				t.Fatalf("CleanupError = %v, потеряна причина Close", err)
			}
		})
	}
}

func TestLockReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	fake := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	capture := serviceWithAcquire(acquiredResult(), fake.release).
		lockPass(context.Background())

	first := capture.release()
	second := capture.release()

	if fake.calls != 1 {
		t.Fatalf("Release вызван %d раз, ожидался 1", fake.calls)
	}
	if first != second {
		t.Fatalf("повторный release вернул другой отчёт: %+v != %+v", first, second)
	}
}

func TestLockPassUsesOneAcquireCycle(t *testing.T) {
	t.Parallel()

	fake := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	calls := 0
	service := &Service{
		acquireGuard: func(context.Context) (pgadvisory.AcquireResult, lockRelease) {
			calls++
			return acquiredResult(), fake.release
		},
	}
	capture := service.lockPass(context.Background())
	capture.release()
	capture.release()

	if calls != 1 {
		t.Fatalf("pgadvisory.Acquire вызван %d раз, ожидался один цикл", calls)
	}
}

func TestAcquireAcquiredPreservesPreparationCloseErrors(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("preparation close failed")
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireAcquired,
		CloseReports: []pgadvisory.CloseReport{{
			Err:    closeErr,
			Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
		}},
	}
	fake := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	capture := serviceWithAcquire(result, fake.release).lockPass(context.Background())

	report := capture.release()
	if !report.OK {
		t.Fatalf("LockReport = %+v, успешное освобождение не должно перезаписываться", report)
	}
	if report.CloseError == nil || !errors.Is(report.CloseError, closeErr) {
		t.Fatalf("LockReport = %+v, ошибка Close подготовки потеряна", report)
	}
	if report.CloseReason != "advisory_connection_close_failed" {
		t.Fatalf("CloseReason = %q, ожидалось advisory_connection_close_failed", report.CloseReason)
	}
	if report.Excluded != true {
		t.Fatal("Excluded = false, ожидалось true")
	}
	if !errors.Is(report.CleanupError(), pgadvisory.ErrCloseFailed) {
		t.Fatalf("CleanupError = %v, потеряна ErrCloseFailed", report.CleanupError())
	}
}

func TestAcquirePartialFailureKeepsBothCloseReasonsWithoutDuplicate(t *testing.T) {
	t.Parallel()

	prepClose := errors.New("preparation close failed")
	releaseClose := errors.New("release close failed")
	release := pgadvisory.ReleaseReport{
		UnlockError:  errors.New("unlock failed"),
		CloseError:   releaseClose,
		Excluded:     true,
		Reason:       pgadvisory.ReasonAdvisoryUnlockFailed,
		CloseReason:  pgadvisory.ReasonAdvisoryConnectionCloseFailed,
		FailedKey:    export.ReconcileLockKey,
		HasFailedKey: true,
	}
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireFailed,
		Busy:    true,
		Key:     export.ReconcileLockKey,
		HasKey:  true,
		Release: &release,
		Err:     release.Err(),
		Reason:  release.Reason,
		CloseReports: []pgadvisory.CloseReport{
			{Err: prepClose, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed},
			{Err: releaseClose, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed},
		},
	}
	capture := serviceWithAcquire(result, nil).lockPass(context.Background())

	if capture.err == nil {
		t.Fatal("AcquireFailed вернул nil")
	}
	if !capture.hasReport {
		t.Fatal("LockReport потерян при AcquireFailed")
	}
	if !errors.Is(capture.report.CloseError, prepClose) {
		t.Fatalf("CloseError = %v, потеряна ошибка предварительного Close", capture.report.CloseError)
	}
	if !errors.Is(capture.report.CloseError, releaseClose) {
		t.Fatalf("CloseError = %v, потеряна ошибка Close освобождения", capture.report.CloseError)
	}
}

func TestLockCaptureReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		parentDone string
		reason     pgadvisory.Reason
		err        error
		want       string
	}{
		{name: "отмена родителя", parentDone: "cancel", err: markLockManagement(context.Canceled), want: "context_cancelled"},
		{name: "deadline родителя", parentDone: "deadline", err: markLockManagement(context.DeadlineExceeded), want: "context_cancelled"},
		{name: "отмена родителя без пометки", parentDone: "cancel", err: context.Canceled, want: "context_cancelled"},
		{name: "локальная отмена при живом родителе", err: markLockManagement(context.Canceled), want: "advisory_acquire_unknown"},
		{name: "timeout захвата", err: markLockManagement(context.DeadlineExceeded), want: "advisory_acquire_unknown"},
		{name: "локальный deadline без пометки", err: context.DeadlineExceeded, want: "advisory_acquire_unknown"},
		{name: "неизвестный захват", err: markLockManagement(errors.New("lost")), want: "advisory_acquire_unknown"},
		{name: "ошибка PostgreSQL при захвате", err: unavailable(markLockManagement(&pgconn.PgError{Code: "08006"})), want: "advisory_acquire_unknown"},
		{name: "ошибка PostgreSQL при получении соединения", err: unavailable(&pgconn.PgError{Code: "08006"}), want: "postgres_unavailable"},
		{name: "исчерпание бюджета", err: fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrCleanupBudgetExhausted), want: "advisory_cleanup_budget_exhausted"},
		{name: "ошибка unlock", err: fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrUnlockFailed), want: "advisory_unlock_failed"},
		{name: "unlock=false", err: fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrUnlockFalse), want: "advisory_unlock_false"},
		{name: "ошибка unlock важнее бюджета и Close", err: errors.Join(fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrUnlockFailed), pgadvisory.ErrCleanupBudgetExhausted, pgadvisory.ErrCloseFailed), want: "advisory_unlock_failed"},
		{name: "unlock=false важнее бюджета", err: errors.Join(fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrUnlockFalse), pgadvisory.ErrCleanupBudgetExhausted), want: "advisory_unlock_false"},
		{name: "исчерпание бюджета важнее Close", err: errors.Join(fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrCleanupBudgetExhausted), pgadvisory.ErrCloseFailed), want: "advisory_cleanup_budget_exhausted"},
		{name: "ошибка Close", err: fmt.Errorf("%w: %w", ErrUnavailable, pgadvisory.ErrCloseFailed), want: "advisory_connection_close_failed"},
		{name: "отказ пула с DeadlineExceeded", reason: pgadvisory.ReasonPostgresUnavailable, err: fmt.Errorf("%w: %w", ErrUnavailable, context.DeadlineExceeded), want: "postgres_unavailable"},
		{name: "отказ пула с Canceled", reason: pgadvisory.ReasonPostgresUnavailable, err: fmt.Errorf("%w: %w", ErrUnavailable, context.Canceled), want: "postgres_unavailable"},
		{name: "отказ пула важнее ошибки Close", reason: pgadvisory.ReasonPostgresUnavailable, err: errors.Join(fmt.Errorf("%w: %w", ErrUnavailable, context.DeadlineExceeded), pgadvisory.ErrCloseFailed), want: "postgres_unavailable"},
		{name: "отказ пула при завершённом родителе", parentDone: "cancel", reason: pgadvisory.ReasonPostgresUnavailable, err: fmt.Errorf("%w: %w", ErrUnavailable, context.DeadlineExceeded), want: "context_cancelled"},
		{name: "неизвестный захват с DeadlineExceeded", err: markLockManagement(context.DeadlineExceeded), want: "advisory_acquire_unknown"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent := context.Background()
			switch test.parentDone {
			case "cancel":
				cancelled, cancel := context.WithCancel(parent)
				cancel()
				parent = cancelled
			case "deadline":
				expired, cancel := context.WithDeadline(parent, time.Now().Add(-time.Second))
				defer cancel()
				parent = expired
			}

			if got := lockCaptureReason(parent, test.reason, test.err); got != test.want {
				t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.want)
			}
		})
	}
}

// TestLockPassLockManagementCleanup проверяет матрицу ошибок захвата на
// границе адаптера. Успешный Close исключённого соединения не отменяет факт
// ошибки управления блокировками, а ошибка пула и отмена до соединения cleanup
// не создают.
func TestLockPassLockManagementCleanup(t *testing.T) {
	t.Parallel()

	acquireErr := errors.New("acquire failed")
	closeErr := errors.New("close failed")
	pgErr := &pgconn.PgError{Code: "08006"}
	unlockFailed := failUnlockReport()
	unlockFalse := failUnlockFalseReport()
	exhausted := exhaustedReport()

	tests := []struct {
		name        string
		result      pgadvisory.AcquireResult
		cancelled   bool
		wantReport  bool
		wantOK      bool
		wantReason  string
		wantCapture string
		wantClose   bool
		wantBudget  bool
		wantErrs    []error
		wantNotErrs []error
	}{
		{
			name: "AcquireUnknown с успешным Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantReport: true, wantReason: "advisory_acquire_unknown",
			wantCapture: "advisory_acquire_unknown",
			wantErrs:    []error{ErrUnavailable, errLockManagement},
		},
		{
			name: "ошибка проверки остатков с успешным Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantReport: true, wantReason: "advisory_acquire_unknown",
			wantCapture: "advisory_acquire_unknown",
			wantErrs:    []error{ErrUnavailable, errLockManagement},
		},
		{
			name: "AcquireUnknown без отчёта Close",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireUnknown,
				Err:     acquireErr,
			},
			wantReport: true, wantReason: "advisory_acquire_unknown",
			wantCapture: "advisory_acquire_unknown",
			wantErrs:    []error{ErrUnavailable, errLockManagement},
		},
		{
			name: "AcquireUnknown с ошибкой Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantReport: true, wantReason: "advisory_acquire_unknown",
			wantCapture: "advisory_acquire_unknown", wantClose: true,
			wantErrs: []error{ErrUnavailable, errLockManagement, pgadvisory.ErrCloseFailed},
		},
		{
			name: "AcquireUnknown с ошибкой Close и исчерпанием бюджета",
			result: pgadvisory.AcquireResult{
				Outcome:         pgadvisory.AcquireUnknown,
				Err:             acquireErr,
				Reason:          pgadvisory.ReasonAdvisoryAcquireUnknown,
				BudgetExhausted: true,
				CloseReports:    []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantReport: true, wantReason: "advisory_acquire_unknown",
			wantCapture: "advisory_acquire_unknown", wantClose: true,
			wantBudget: true,
			wantErrs:   []error{ErrUnavailable, errLockManagement, pgadvisory.ErrCloseFailed, pgadvisory.ErrCleanupBudgetExhausted},
		},
		{
			name: "ошибка пула без исключённого соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     pgErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantCapture: "postgres_unavailable",
			wantErrs:    []error{ErrUnavailable},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "ошибка пула после успешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantCapture: "postgres_unavailable",
			wantErrs:    []error{ErrUnavailable},
			wantNotErrs: []error{errLockManagement, pgadvisory.ErrCloseFailed},
		},
		{
			name: "ошибка пула после ошибки предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantReport: true, wantOK: true, wantReason: "advisory_connection_close_failed",
			wantCapture: "postgres_unavailable", wantClose: true,
			wantErrs: []error{ErrUnavailable, pgadvisory.ErrCloseFailed},
		},
		{
			name: "отмена до получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			cancelled:   true,
			wantCapture: "context_cancelled",
			wantErrs:    []error{ErrUnavailable, context.Canceled},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "отмена между захватами",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			cancelled:   true,
			wantReport:  true,
			wantReason:  "advisory_acquire_unknown",
			wantCapture: "context_cancelled",
			wantErrs:    []error{ErrUnavailable, context.Canceled, errLockManagement},
		},
		{
			name: "неуспешное частичное освобождение unlock",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &unlockFailed,
				Err:     unlockFailed.Err(),
				Reason:  unlockFailed.Reason,
			},
			wantReport: true, wantReason: "advisory_unlock_failed",
			wantCapture: "advisory_unlock_failed",
			wantErrs:    []error{ErrUnavailable, pgadvisory.ErrUnlockFailed},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "неуспешное частичное освобождение unlock=false",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &unlockFalse,
				Err:     unlockFalse.Err(),
				Reason:  unlockFalse.Reason,
			},
			wantReport: true, wantReason: "advisory_unlock_false",
			wantCapture: "advisory_unlock_false",
			wantErrs:    []error{ErrUnavailable, pgadvisory.ErrUnlockFalse},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "исчерпание бюджета при частичном освобождении",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &exhausted,
				Err:     exhausted.Err(),
				Reason:  exhausted.Reason,
			},
			wantReport:  true,
			wantReason:  "advisory_cleanup_budget_exhausted",
			wantCapture: "advisory_cleanup_budget_exhausted",
			wantBudget:  true,
			wantErrs:    []error{ErrUnavailable, pgadvisory.ErrCleanupBudgetExhausted},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			if test.cancelled {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelCtx
			}

			capture := serviceWithAcquire(test.result, nil).lockPass(ctx)
			if capture.acquired {
				t.Fatal("неуспешный захват объявлен acquired")
			}
			if capture.hasReport != test.wantReport {
				t.Fatalf("hasReport = %t, ожидалось %t; отчёт %+v", capture.hasReport, test.wantReport, capture.report)
			}
			if test.wantReport {
				if capture.report.OK != test.wantOK {
					t.Fatalf("LockReport.OK = %t, ожидалось %t; отчёт %+v", capture.report.OK, test.wantOK, capture.report)
				}
				if got := cleanupReason(capture.report); got != test.wantReason {
					t.Fatalf("cleanupReason = %q, ожидалось %q", got, test.wantReason)
				}
				if (capture.report.CloseError != nil) != test.wantClose {
					t.Fatalf("CloseError = %v, ожидалось наличие=%t", capture.report.CloseError, test.wantClose)
				}
				if test.wantClose && capture.report.CloseReason == "" {
					t.Fatal("CloseReason потерян при ошибке Close")
				}
				if capture.report.BudgetExhausted != test.wantBudget {
					t.Fatalf("BudgetExhausted = %t, ожидалось %t", capture.report.BudgetExhausted, test.wantBudget)
				}
			}
			if test.wantCapture != "" {
				if capture.err == nil {
					t.Fatal("capture.err = nil, ожидалась ошибка")
				}
				if got := lockCaptureReason(ctx, capture.reason, capture.err); got != test.wantCapture {
					t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.wantCapture)
				}
			}
			for _, want := range test.wantErrs {
				if !errors.Is(capture.err, want) {
					t.Fatalf("err = %v, потеряна причина %v", capture.err, want)
				}
			}
			for _, notWant := range test.wantNotErrs {
				if errors.Is(capture.err, notWant) {
					t.Fatalf("err = %v, не ожидалась причина %v", capture.err, notWant)
				}
			}
		})
	}
}
