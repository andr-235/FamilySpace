package spacedeletion

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

func idleSteps() *passSteps {
	return &passSteps{
		pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
		purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
	}
}

func purgingSteps(spaceID string, purge func(context.Context, string) (bool, error)) *passSteps {
	return &passSteps{
		pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
		purgingIDs: func(context.Context) ([]string, error) { return []string{spaceID}, nil },
		purge:      purge,
	}
}

func newPassTestService(result pgadvisory.AcquireResult, release lockRelease,
	steps *passSteps, timeout time.Duration,
) *Service {
	options := DefaultOptions()
	if timeout > 0 {
		options.PassTimeout = timeout
	}
	return &Service{
		acquireGuard: func(context.Context) (pgadvisory.AcquireResult, lockRelease) {
			return result, release
		},
		passSteps: steps,
		options:   options,
		now:       time.Now,
		// Тестовый экземпляр должен иметь тот же канал пробуждения, что и
		// production-конструктор: иначе проверка отправки сигнала была бы
		// ложной (запись в nil-канал молча отбрасывается).
		wake: make(chan struct{}, 1),
	}
}

func acquiredService(report pgadvisory.ReleaseReport, steps *passSteps, timeout time.Duration) *Service {
	release := func() pgadvisory.ReleaseReport { return report }
	return newPassTestService(pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired},
		release, steps, timeout)
}

func acquireFailedService(report pgadvisory.ReleaseReport, steps *passSteps) *Service {
	result := pgadvisory.AcquireResult{
		Outcome:         pgadvisory.AcquireFailed,
		Key:             export.ReconcileLockKey,
		HasKey:          true,
		Busy:            true,
		BudgetExhausted: report.BudgetExhausted,
		Release:         &report,
		Err:             report.Err(),
		Reason:          report.Reason,
	}
	return newPassTestService(result, nil, steps, 0)
}

func failUnlockReport() pgadvisory.ReleaseReport {
	return pgadvisory.ReleaseReport{
		FailedKey:    export.ReconcileLockKey,
		HasFailedKey: true,
		UnlockError:  errors.New("unlock failed"),
		Excluded:     true,
		Reason:       pgadvisory.ReasonAdvisoryUnlockFailed,
	}
}

func failUnlockFalseReport() pgadvisory.ReleaseReport {
	return pgadvisory.ReleaseReport{
		FailedKey:    export.ReconcileLockKey,
		HasFailedKey: true,
		UnlockFalse:  true,
		Excluded:     true,
		Reason:       pgadvisory.ReasonAdvisoryUnlockFalse,
	}
}

func exhaustedReport() pgadvisory.ReleaseReport {
	return pgadvisory.ReleaseReport{
		FailedKey:       export.ReconcileLockKey,
		HasFailedKey:    true,
		Excluded:        true,
		BudgetExhausted: true,
		Reason:          pgadvisory.ReasonAdvisoryCleanupBudgetExhausted,
	}
}

func TestProcessPassNoWorkAndSuccess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		steps       *passSteps
		wantOutcome Outcome
		wantPurged  int
	}{
		{"no work", idleSteps(), OutcomeNoWork, 0},
		{
			name: "success",
			steps: purgingSteps("space-1", func(context.Context, string) (bool, error) {
				return true, nil
			}),
			wantOutcome: OutcomeSucceeded,
			wantPurged:  1,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			result := acquiredService(pgadvisory.ReleaseReport{OK: true}, test.steps, 0).
				processPass(context.Background(), TriggerTick, 0, nil)

			if result.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", result.Outcome, test.wantOutcome)
			}
			if result.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", result.Purged, test.wantPurged)
			}
			if result.CleanupFailed {
				t.Fatal("CleanupFailed = true при успешном освобождении")
			}
			if result.ResultError() != nil {
				t.Fatalf("Err = %v, ожидался nil", result.ResultError())
			}
		})
	}
}

func TestProcessPassCleanupFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		report      pgadvisory.ReleaseReport
		steps       *passSteps
		wantOutcome Outcome
		wantPurged  int
		wantReason  string
		wantCause   error
	}{
		{
			name:        "ошибка освобождения без работы",
			report:      failUnlockReport(),
			steps:       idleSteps(),
			wantOutcome: OutcomeRetryableFailure,
			wantReason:  "advisory_unlock_failed",
			wantCause:   pgadvisory.ErrUnlockFailed,
		},
		{
			name:        "unlock=false после очистки",
			report:      failUnlockFalseReport(),
			steps:       purgingSteps("space-1", func(context.Context, string) (bool, error) { return true, nil }),
			wantOutcome: OutcomePartial,
			wantPurged:  1,
			wantReason:  "advisory_unlock_false",
			wantCause:   pgadvisory.ErrUnlockFalse,
		},
		{
			name:        "исчерпание бюджета",
			report:      exhaustedReport(),
			steps:       idleSteps(),
			wantOutcome: OutcomeRetryableFailure,
			wantReason:  "advisory_cleanup_budget_exhausted",
			wantCause:   pgadvisory.ErrCleanupBudgetExhausted,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			result := acquiredService(test.report, test.steps, 0).
				processPass(context.Background(), TriggerTick, 0, nil)

			if result.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", result.Outcome, test.wantOutcome)
			}
			if result.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", result.Purged, test.wantPurged)
			}
			if !result.CleanupFailed {
				t.Fatal("CleanupFailed = false при неуспешном освобождении")
			}
			if result.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", result.CleanupReason, test.wantReason)
			}
			if result.Failed != 0 {
				t.Fatalf("Failed = %d, cleanup не должен создавать неуспешное пространство", result.Failed)
			}
			if !errors.Is(result.ResultError(), ErrUnavailable) {
				t.Fatalf("Err = %v, ожидалась ErrUnavailable", result.ResultError())
			}
			if !errors.Is(result.ResultError(), test.wantCause) {
				t.Fatalf("Err = %v, потеряна причина %v", result.ResultError(), test.wantCause)
			}
		})
	}
}

func TestProcessPassPriorities(t *testing.T) {
	t.Parallel()

	permanent := permanentData("нестабильный манифест")

	tests := []struct {
		name            string
		report          pgadvisory.ReleaseReport
		steps           *passSteps
		timeout         time.Duration
		parentCancelled bool
		wantOutcome     Outcome
		wantErr         error
		wantPurged      int
	}{
		{
			name:            "отмена родителя важнее cleanup",
			report:          failUnlockReport(),
			steps:           purgingSteps("space-1", func(context.Context, string) (bool, error) { return true, nil }),
			parentCancelled: true,
			wantOutcome:     OutcomeCancelled,
			wantErr:         context.Canceled,
			wantPurged:      1,
		},
		{
			name:   "timeout прохода важнее cleanup",
			report: failUnlockReport(),
			steps: purgingSteps("space-1", func(ctx context.Context, _ string) (bool, error) {
				<-ctx.Done()
				return true, nil
			}),
			timeout:     20 * time.Millisecond,
			wantOutcome: OutcomeTimeout,
			wantErr:     context.DeadlineExceeded,
			wantPurged:  1,
		},
		{
			name:   "постоянная ошибка важнее cleanup",
			report: failUnlockReport(),
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) {
					return []string{"space-1"}, nil
				},
				transition: func(context.Context, string) (bool, error) {
					return false, permanent
				},
				purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
			},
			wantOutcome: OutcomePermanentFailure,
			wantErr:     errPermanentData,
		},
		{
			name: "локальный timeout unlock не становится timeout прохода",
			report: pgadvisory.ReleaseReport{
				FailedKey:    export.ReconcileLockKey,
				HasFailedKey: true,
				UnlockError:  context.DeadlineExceeded,
				Excluded:     true,
				Reason:       pgadvisory.ReasonAdvisoryUnlockFailed,
			},
			steps:       idleSteps(),
			timeout:     time.Minute,
			wantOutcome: OutcomeRetryableFailure,
		},
		{
			name:   "локальная отмена операции не становится cancelled",
			report: pgadvisory.ReleaseReport{OK: true},
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) {
					return nil, context.Canceled
				},
			},
			timeout:     time.Minute,
			wantOutcome: OutcomeRetryableFailure,
			wantErr:     context.Canceled,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			if test.parentCancelled {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelCtx
			}

			result := acquiredService(test.report, test.steps, test.timeout).
				processPass(ctx, TriggerTick, 0, nil)

			if result.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", result.Outcome, test.wantOutcome)
			}
			if result.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", result.Purged, test.wantPurged)
			}
			if test.wantErr != nil && !errors.Is(result.ResultError(), test.wantErr) {
				t.Fatalf("Err = %v, ожидалась причина %v", result.ResultError(), test.wantErr)
			}
			if test.wantOutcome == OutcomeRetryableFailure && result.Outcome == OutcomeTimeout {
				t.Fatal("локальная ошибка ошибочно повышена до timeout")
			}
		})
	}
}

func TestProcessPassAcquireFailureDoesNotRunDomainWork(t *testing.T) {
	t.Parallel()

	calls := 0
	steps := &passSteps{
		pendingIDs: func(context.Context) ([]string, error) {
			calls++
			return []string{"space-1"}, nil
		},
		purgingIDs: func(context.Context) ([]string, error) {
			calls++
			return nil, nil
		},
		transition: func(context.Context, string) (bool, error) {
			calls++
			return false, nil
		},
		purge: func(context.Context, string) (bool, error) {
			calls++
			return true, nil
		},
	}
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireFailed,
		Err:     &pgconn.PgError{Code: "08006"},
		Reason:  pgadvisory.ReasonPostgresUnavailable,
	}
	pass := newPassTestService(result, nil, steps, 0).
		processPass(context.Background(), TriggerTick, 0, nil)

	if pass.Outcome != OutcomeRetryableFailure {
		t.Fatalf("Outcome = %q, ожидался retryable_failure", pass.Outcome)
	}
	if calls != 0 {
		t.Fatalf("доменные шаги вызваны %d раз при неуспешном захвате", calls)
	}
	if pass.CleanupFailed {
		t.Fatal("CleanupFailed = true при ошибке получения соединения")
	}
	if !errors.Is(pass.ResultError(), ErrUnavailable) {
		t.Fatalf("Err = %v, ожидалась ErrUnavailable", pass.ResultError())
	}
}

func TestProcessDueCompatibility(t *testing.T) {
	t.Parallel()

	t.Run("успех", func(t *testing.T) {
		t.Parallel()
		service := acquiredService(pgadvisory.ReleaseReport{OK: true},
			purgingSteps("space-1", func(context.Context, string) (bool, error) { return true, nil }), 0)
		purged, err := service.ProcessDue(context.Background(), nil)
		if purged != 1 || err != nil {
			t.Fatalf("ProcessDue = (%d, %v), ожидалось (1, nil)", purged, err)
		}
	})

	t.Run("cleanup-ошибка", func(t *testing.T) {
		t.Parallel()
		service := acquiredService(failUnlockReport(), idleSteps(), 0)
		purged, err := service.ProcessDue(context.Background(), nil)
		if purged != 0 || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("ProcessDue = (%d, %v), ожидалось (0, ErrUnavailable)", purged, err)
		}
	})
}

func TestCheckDueSkips(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		result      pgadvisory.AcquireResult
		wantReason  string
		wantCleanup bool
	}{
		{
			name: "первый ключ занят",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     PurgeLockKey,
				HasKey:  true,
			},
			wantReason: "purge_lock_busy",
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
			wantReason: "reconcile_lock_busy",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			steps := &passSteps{transition: func(context.Context, string) (bool, error) {
				calls++
				return true, nil
			}}
			service := newPassTestService(test.result, nil, steps, 0)

			due, err := service.checkDue(context.Background(), "space-1")
			if err != nil {
				t.Fatalf("checkDue вернул ошибку: %v", err)
			}
			if !due.Skipped {
				t.Fatal("Skipped = false при занятой блокировке")
			}
			if due.Reason != test.wantReason {
				t.Fatalf("Reason = %q, ожидалось %q", due.Reason, test.wantReason)
			}
			if due.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", due.CleanupFailed, test.wantCleanup)
			}
			if calls != 0 {
				t.Fatalf("переход выполнен %d раз при занятой блокировке", calls)
			}
		})
	}
}

func TestCheckDuePartialCleanupFailure(t *testing.T) {
	t.Parallel()

	report := failUnlockReport()
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireFailed,
		Busy:    true,
		Key:     export.ReconcileLockKey,
		HasKey:  true,
		Release: &report,
		Err:     report.Err(),
		Reason:  report.Reason,
	}
	service := newPassTestService(result, nil, &passSteps{}, 0)

	due, err := service.checkDue(context.Background(), "space-1")
	if err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("checkDue err = %v, ожидалась безопасная ошибка", err)
	}
	if due.Skipped {
		t.Fatal("AcquireFailed превращён в обычный пропуск")
	}
	if !due.CleanupFailed {
		t.Fatal("CleanupFailed = false при неуспешном частичном освобождении")
	}
	if due.CleanupReason != "advisory_unlock_failed" {
		t.Fatalf("CleanupReason = %q, ожидалось advisory_unlock_failed", due.CleanupReason)
	}
	if !errors.Is(due.CleanupErr, pgadvisory.ErrUnlockFailed) {
		t.Fatalf("CleanupErr = %v, потеряна ErrUnlockFailed", due.CleanupErr)
	}
}

func TestCheckDueCommittedAndCleanup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		report        pgadvisory.ReleaseReport
		wantCleanup   bool
		wantReason    string
		wantCause     error
		wantPublicErr bool
	}{
		{
			name:   "успешное освобождение",
			report: pgadvisory.ReleaseReport{OK: true},
		},
		{
			name:          "ошибка освобождения",
			report:        failUnlockReport(),
			wantCleanup:   true,
			wantReason:    "advisory_unlock_failed",
			wantCause:     pgadvisory.ErrUnlockFailed,
			wantPublicErr: true,
		},
		{
			name:          "исчерпание бюджета после COMMIT",
			report:        exhaustedReport(),
			wantCleanup:   true,
			wantReason:    "advisory_cleanup_budget_exhausted",
			wantCause:     pgadvisory.ErrCleanupBudgetExhausted,
			wantPublicErr: true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			steps := &passSteps{transition: func(context.Context, string) (bool, error) {
				return true, nil
			}}
			service := acquiredService(test.report, steps, 0)

			due, err := service.checkDue(context.Background(), "space-1")
			if err != nil {
				t.Fatalf("checkDue вернул ошибку: %v", err)
			}
			if !due.Transitioned {
				t.Fatal("Transitioned = false после подтверждённого COMMIT")
			}
			if due.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", due.CleanupFailed, test.wantCleanup)
			}
			if due.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", due.CleanupReason, test.wantReason)
			}
			if test.wantCause != nil && !errors.Is(due.CleanupErr, test.wantCause) {
				t.Fatalf("CleanupErr = %v, потеряна причина %v", due.CleanupErr, test.wantCause)
			}

			transitioned, publicErr := service.CheckDue(context.Background(), "space-1")
			if transitioned != true {
				t.Fatalf("CheckDue = %t, ожидалось true", transitioned)
			}
			if test.wantPublicErr {
				if !errors.Is(publicErr, ErrUnavailable) {
					t.Fatalf("CheckDue err = %v, ожидалась ErrUnavailable", publicErr)
				}
			} else if publicErr != nil {
				t.Fatalf("CheckDue err = %v, ожидался nil", publicErr)
			}
		})
	}
}

func TestCheckDueErrorBeforeCommit(t *testing.T) {
	t.Parallel()

	cause := permanentData("нет срока очистки")
	steps := &passSteps{transition: func(context.Context, string) (bool, error) {
		return false, cause
	}}
	service := acquiredService(pgadvisory.ReleaseReport{OK: true}, steps, 0)

	due, err := service.checkDue(context.Background(), "space-1")
	if err == nil {
		t.Fatal("checkDue вернул успех при ошибке до COMMIT")
	}
	if due.Transitioned {
		t.Fatal("Transitioned = true без успешного COMMIT")
	}
	if due.CleanupFailed {
		t.Fatal("CleanupFailed = true при успешном освобождении")
	}
	if !errors.Is(err, errPermanentData) {
		t.Fatalf("err = %v, потеряна первичная причина", err)
	}
}

func TestCheckDueAcquireFailureIsNotSkip(t *testing.T) {
	t.Parallel()

	calls := 0
	steps := &passSteps{transition: func(context.Context, string) (bool, error) {
		calls++
		return true, nil
	}}
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireFailed,
		Err:     &pgconn.PgError{Code: "08006"},
		Reason:  pgadvisory.ReasonPostgresUnavailable,
	}
	service := newPassTestService(result, nil, steps, 0)

	due, err := service.checkDue(context.Background(), "space-1")
	if err == nil {
		t.Fatal("AcquireFailed превращён в обычный пропуск")
	}
	if due.Skipped {
		t.Fatal("Skipped = true при AcquireFailed")
	}
	if due.Transitioned {
		t.Fatal("Transitioned = true при неуспешном захвате")
	}
	if calls != 0 {
		t.Fatalf("переход выполнен %d раз при неуспешном захвате", calls)
	}
}

func TestMergeDueCleanupSuccessfulReportDoesNotFail(t *testing.T) {
	t.Parallel()

	var result dueResult
	mergeDueCleanup(&result, LockReport{OK: true})
	if result.CleanupFailed {
		t.Fatal("успешное освобождение установило CleanupFailed")
	}
	if result.CleanupReason != "" || result.CleanupErr != nil {
		t.Fatalf("успешное освобождение оставило причину: %+v", result)
	}
}

func TestCompatibleCheckDueKeepsTransitionOnCleanupFailure(t *testing.T) {
	t.Parallel()

	transitioned, err := compatibleCheckDue(dueResult{Transitioned: true, CleanupFailed: true}, nil)
	if !transitioned {
		t.Fatal("подтверждённый переход потерян из-за cleanup-ошибки")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, ожидалась ErrUnavailable", err)
	}
}

// TestProcessPassLockManagementCleanup проверяет D1 на рабочем пути processPass:
// ошибка проверки остатков и неизвестный захват дают CleanupFailed, ошибка пула
// и отмена до соединения — нет, а первичная причина частичного освобождения не
// подменяется общей категорией захвата.
func TestProcessPassLockManagementCleanup(t *testing.T) {
	t.Parallel()

	acquireErr := errors.New("acquire failed")
	closeErr := errors.New("close failed")
	pgErr := &pgconn.PgError{Code: "08006"}
	unlockFailed := failUnlockReport()
	unlockFalse := failUnlockFalseReport()
	exhausted := exhaustedReport()

	tests := []struct {
		name         string
		result       pgadvisory.AcquireResult
		release      lockRelease
		cancelled    bool
		wantOutcome  Outcome
		wantPurged   int
		wantFailed   int
		wantCalls    int
		wantCleanup  bool
		wantReason   string
		wantErrs     []error
		wantNotErrs  []error
		wantNilError bool
	}{
		{
			name:   "успешный захват и освобождение",
			result: pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired},
			release: func() pgadvisory.ReleaseReport {
				return pgadvisory.ReleaseReport{OK: true}
			},
			wantOutcome:  OutcomeNoWork,
			wantCalls:    2,
			wantNilError: true,
		},
		{
			name: "первый ключ занят",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     PurgeLockKey,
				HasKey:  true,
			},
			wantOutcome:  OutcomeSkippedPurgeLock,
			wantNilError: true,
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
			wantOutcome:  OutcomeSkippedReconcileLock,
			wantNilError: true,
		},
		{
			name: "AcquireUnknown с успешным Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_acquire_unknown",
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_acquire_unknown",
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_acquire_unknown",
			wantErrs:    []error{ErrUnavailable, errLockManagement, pgadvisory.ErrCloseFailed},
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_acquire_unknown",
			wantErrs:    []error{ErrUnavailable, errLockManagement, pgadvisory.ErrCloseFailed, pgadvisory.ErrCleanupBudgetExhausted},
		},
		{
			name: "ошибка пула без исключённого соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     pgErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantOutcome: OutcomeRetryableFailure,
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
			wantOutcome: OutcomeRetryableFailure,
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_connection_close_failed",
			wantErrs:    []error{ErrUnavailable, pgadvisory.ErrCloseFailed},
		},
		{
			name: "отмена до получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			cancelled:   true,
			wantOutcome: OutcomeCancelled,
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
			wantOutcome: OutcomeCancelled,
			wantCleanup: true,
			wantReason:  "advisory_acquire_unknown",
			wantErrs:    []error{ErrUnavailable, context.Canceled},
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_unlock_failed",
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_unlock_false",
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
			wantOutcome: OutcomeRetryableFailure,
			wantCleanup: true,
			wantReason:  "advisory_cleanup_budget_exhausted",
			wantErrs:    []error{ErrUnavailable, pgadvisory.ErrCleanupBudgetExhausted},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			steps := &passSteps{
				pendingIDs: func(context.Context) ([]string, error) {
					calls++
					return nil, nil
				},
				purgingIDs: func(context.Context) ([]string, error) {
					calls++
					return nil, nil
				},
				transition: func(context.Context, string) (bool, error) {
					calls++
					return false, nil
				},
				purge: func(context.Context, string) (bool, error) {
					calls++
					return true, nil
				},
			}

			ctx := context.Background()
			if test.cancelled {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelCtx
			}

			pass := newPassTestService(test.result, test.release, steps, 0).
				processPass(ctx, TriggerTick, 0, nil)

			if pass.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", pass.Outcome, test.wantOutcome)
			}
			if pass.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", pass.Purged, test.wantPurged)
			}
			if pass.Failed != test.wantFailed {
				t.Fatalf("Failed = %d, ожидалось %d", pass.Failed, test.wantFailed)
			}
			if calls != test.wantCalls {
				t.Fatalf("доменные шаги вызваны %d раз, ожидалось %d", calls, test.wantCalls)
			}
			if pass.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", pass.CleanupFailed, test.wantCleanup)
			}
			if pass.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", pass.CleanupReason, test.wantReason)
			}
			if test.wantNilError {
				if pass.ResultError() != nil {
					t.Fatalf("Err = %v, ожидался nil", pass.ResultError())
				}
			} else if pass.ResultError() == nil {
				t.Fatal("Err = nil, ожидалась ошибка")
			}
			for _, want := range test.wantErrs {
				if !errors.Is(pass.ResultError(), want) {
					t.Fatalf("Err = %v, потеряна причина %v", pass.ResultError(), want)
				}
			}
			for _, notWant := range test.wantNotErrs {
				if errors.Is(pass.ResultError(), notWant) {
					t.Fatalf("Err = %v, не ожидалась причина %v", pass.ResultError(), notWant)
				}
			}
		})
	}
}

// TestProcessPassReleasesOnEarlyExit покрывает D2: после успешного захвата
// освобождение вызывается ровно один раз и на раннем выходе, а cleanup-ошибка
// не перезаписывает первичную ошибку шага.
func TestProcessPassReleasesOnEarlyExit(t *testing.T) {
	t.Parallel()

	pendingErr := errors.New("pending query failed")
	purgingErr := errors.New("purging query failed")

	tests := []struct {
		name        string
		steps       *passSteps
		report      pgadvisory.ReleaseReport
		wantErr     error
		wantCleanup bool
		wantReason  string
	}{
		{
			name: "ошибка pendingSpaceIDs",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, pendingErr },
			},
			report:  pgadvisory.ReleaseReport{OK: true},
			wantErr: pendingErr,
		},
		{
			name: "ошибка purgingSpaceIDs",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return nil, purgingErr },
			},
			report:  pgadvisory.ReleaseReport{OK: true},
			wantErr: purgingErr,
		},
		{
			name: "ошибка pendingSpaceIDs и release",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, pendingErr },
			},
			report:      failUnlockReport(),
			wantErr:     pendingErr,
			wantCleanup: true,
			wantReason:  "advisory_unlock_failed",
		},
		{
			name: "ошибка purgingSpaceIDs и release unlock=false",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return nil, purgingErr },
			},
			report:      failUnlockFalseReport(),
			wantErr:     purgingErr,
			wantCleanup: true,
			wantReason:  "advisory_unlock_false",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			domainCalls := 0
			steps := test.steps
			steps.transition = func(context.Context, string) (bool, error) {
				domainCalls++
				return false, nil
			}
			steps.purge = func(context.Context, string) (bool, error) {
				domainCalls++
				return true, nil
			}

			release := &fakeRelease{report: test.report}
			result := newPassTestService(acquiredResult(), release.release, steps, 0).
				processPass(context.Background(), TriggerTick, 0, nil)

			if release.calls != 1 {
				t.Fatalf("release вызван %d раз, ожидался 1", release.calls)
			}
			if domainCalls != 0 {
				t.Fatalf("доменные шаги вызваны %d раз после раннего выхода", domainCalls)
			}
			if result.Outcome != OutcomeRetryableFailure {
				t.Fatalf("Outcome = %q, ожидался retryable_failure", result.Outcome)
			}
			if !errors.Is(result.ResultError(), test.wantErr) {
				t.Fatalf("Err = %v, потеряна первичная ошибка %v", result.ResultError(), test.wantErr)
			}
			if result.Failed != 0 {
				t.Fatalf("Failed = %d, cleanup не должен создавать пространство", result.Failed)
			}
			if result.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", result.CleanupFailed, test.wantCleanup)
			}
			if result.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", result.CleanupReason, test.wantReason)
			}
			if test.wantCleanup && errors.Is(result.ResultError(), pgadvisory.ErrUnlockFailed) {
				t.Fatal("cleanup-ошибка перезаписала первичную ошибку шага")
			}
		})
	}
}

// TestProcessPassPreparationCloseError покрывает D3: ошибка Close при
// подготовке Acquire сохраняется в итоговом PassResult, даже если терминальный
// Release успешен.
func TestProcessPassPreparationCloseError(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("preparation close failed")
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireAcquired,
		CloseReports: []pgadvisory.CloseReport{{
			Err:    closeErr,
			Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
		}},
	}

	tests := []struct {
		name        string
		steps       *passSteps
		wantOutcome Outcome
		wantPurged  int
	}{
		{
			name:        "без доменной работы",
			steps:       idleSteps(),
			wantOutcome: OutcomeRetryableFailure,
		},
		{
			name: "с подтверждённым прогрессом",
			steps: purgingSteps("space-1", func(context.Context, string) (bool, error) {
				return true, nil
			}),
			wantOutcome: OutcomePartial,
			wantPurged:  1,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
			pass := newPassTestService(result, release.release, test.steps, 0).
				processPass(context.Background(), TriggerTick, 0, nil)

			if release.calls != 1 {
				t.Fatalf("release вызван %d раз, ожидался 1", release.calls)
			}
			if pass.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", pass.Outcome, test.wantOutcome)
			}
			if pass.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", pass.Purged, test.wantPurged)
			}
			if pass.Failed != 0 {
				t.Fatalf("Failed = %d, ожидалось 0", pass.Failed)
			}
			if !pass.CleanupFailed {
				t.Fatal("CleanupFailed = false при ошибке Close подготовки")
			}
			if pass.CleanupReason != "advisory_connection_close_failed" {
				t.Fatalf("CleanupReason = %q, ожидалось advisory_connection_close_failed", pass.CleanupReason)
			}
			if !errors.Is(pass.ResultError(), pgadvisory.ErrCloseFailed) {
				t.Fatalf("Err = %v, потеряна ErrCloseFailed", pass.ResultError())
			}
			if !errors.Is(pass.ResultError(), ErrUnavailable) {
				t.Fatalf("Err = %v, потеряна ErrUnavailable", pass.ResultError())
			}
		})
	}
}

// TestCheckDuePartialReleaseKeepsPrimaryReason покрывает D4: основная причина
// due.Reason не подменяется общей категорией захвата, а ошибка Close остаётся
// отдельным фактом.
func TestCheckDuePartialReleaseKeepsPrimaryReason(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("close failed")
	withClose := failUnlockReport()
	withClose.CloseError = closeErr
	withClose.CloseReason = pgadvisory.ReasonAdvisoryConnectionCloseFailed

	tests := []struct {
		name            string
		report          pgadvisory.ReleaseReport
		wantReason      string
		wantErrs        []error
		wantClose       bool
		wantCloseReason string
	}{
		{
			name:       "unlock failed",
			report:     failUnlockReport(),
			wantReason: "advisory_unlock_failed",
			wantErrs:   []error{pgadvisory.ErrUnlockFailed},
		},
		{
			name:       "unlock false",
			report:     failUnlockFalseReport(),
			wantReason: "advisory_unlock_false",
			wantErrs:   []error{pgadvisory.ErrUnlockFalse},
		},
		{
			name:            "unlock failed и Close",
			report:          withClose,
			wantReason:      "advisory_unlock_failed",
			wantErrs:        []error{pgadvisory.ErrUnlockFailed, pgadvisory.ErrCloseFailed},
			wantClose:       true,
			wantCloseReason: "advisory_connection_close_failed",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			result := pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &test.report,
				Err:     test.report.Err(),
				Reason:  test.report.Reason,
			}

			capture := serviceWithAcquire(result, nil).lockPass(context.Background())
			if capture.acquired {
				t.Fatal("AcquireFailed превращён в успешный захват")
			}
			if capture.outcome != "" {
				t.Fatalf("capture.outcome = %q, AcquireFailed превращён в пропуск", capture.outcome)
			}
			if got := lockCaptureReason(context.Background(), capture.reason, capture.err); got != test.wantReason {
				t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.wantReason)
			}
			if got := lockCaptureReason(context.Background(), capture.reason, capture.err); got == "advisory_acquire_unknown" {
				t.Fatal("первичная причина частичного освобождения заменена категорией захвата")
			}
			if (capture.report.CloseError != nil) != test.wantClose {
				t.Fatalf("CloseError = %v, ожидалось наличие=%t", capture.report.CloseError, test.wantClose)
			}
			if capture.report.CloseReason != test.wantCloseReason {
				t.Fatalf("CloseReason = %q, ожидалось %q", capture.report.CloseReason, test.wantCloseReason)
			}

			due, err := newPassTestService(result, nil, &passSteps{}, 0).
				checkDue(context.Background(), "space-1")
			if err == nil || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("checkDue err = %v, ожидалась безопасная ошибка", err)
			}
			if due.Skipped {
				t.Fatal("AcquireFailed превращён в обычный пропуск")
			}
			if due.Reason != test.wantReason {
				t.Fatalf("due.Reason = %q, ожидалось %q", due.Reason, test.wantReason)
			}
			if !due.CleanupFailed {
				t.Fatal("CleanupFailed = false при неуспешном частичном освобождении")
			}
			if due.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", due.CleanupReason, test.wantReason)
			}
			for _, want := range test.wantErrs {
				if !errors.Is(due.CleanupErr, want) {
					t.Fatalf("CleanupErr = %v, потеряна причина %v", due.CleanupErr, want)
				}
			}

			transitioned, publicErr := newPassTestService(result, nil, &passSteps{}, 0).
				CheckDue(context.Background(), "space-1")
			if transitioned {
				t.Fatal("CheckDue объявил переход при ошибке захвата")
			}
			if !errors.Is(publicErr, ErrUnavailable) {
				t.Fatalf("CheckDue err = %v, ожидалась ErrUnavailable", publicErr)
			}
		})
	}
}

// TestCheckDueLockManagementCleanup проверяет D1 на внутреннем dueResult:
// основная Reason соответствует семантике отмены или захвата, CleanupReason
// сохраняет cleanup-факт, а успешный Close не скрывает ошибку управления.
func TestCheckDueLockManagementCleanup(t *testing.T) {
	t.Parallel()

	acquireErr := errors.New("acquire failed")
	closeErr := errors.New("close failed")
	pgErr := &pgconn.PgError{Code: "08006"}
	unlockFailed := failUnlockReport()
	exhausted := exhaustedReport()

	tests := []struct {
		name              string
		result            pgadvisory.AcquireResult
		cancelled         bool
		wantReason        string
		wantCleanup       bool
		wantCleanupReason string
		wantErrs          []error
		wantCleanupErrs   []error
	}{
		{
			name: "AcquireUnknown с успешным Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantReason: "advisory_acquire_unknown", wantCleanup: true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков с успешным Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantReason: "advisory_acquire_unknown", wantCleanup: true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка пула",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     pgErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantReason: "postgres_unavailable",
			wantErrs:   []error{ErrUnavailable},
		},
		{
			name: "отмена до получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			cancelled:  true,
			wantReason: "context_cancelled",
			wantErrs:   []error{ErrUnavailable, context.Canceled},
		},
		{
			name: "отмена между захватами",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			cancelled:         true,
			wantReason:        "context_cancelled",
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "AcquireUnknown с ошибкой Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          acquireErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantReason: "advisory_acquire_unknown", wantCleanup: true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement},
			wantCleanupErrs:   []error{pgadvisory.ErrCloseFailed},
		},
		{
			name: "неуспешное частичное освобождение",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &unlockFailed,
				Err:     unlockFailed.Err(),
				Reason:  unlockFailed.Reason,
			},
			wantReason: "advisory_unlock_failed", wantCleanup: true,
			wantCleanupReason: "advisory_unlock_failed",
			wantErrs:          []error{ErrUnavailable},
			wantCleanupErrs:   []error{pgadvisory.ErrUnlockFailed},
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
			wantReason: "advisory_cleanup_budget_exhausted", wantCleanup: true,
			wantCleanupReason: "advisory_cleanup_budget_exhausted",
			wantErrs:          []error{ErrUnavailable, pgadvisory.ErrCleanupBudgetExhausted},
			wantCleanupErrs:   []error{pgadvisory.ErrCleanupBudgetExhausted},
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

			due, err := newPassTestService(test.result, nil, &passSteps{}, 0).
				checkDue(ctx, "space-1")
			if err == nil {
				t.Fatal("checkDue вернул nil, ожидалась ошибка управления блокировками")
			}
			if due.Skipped {
				t.Fatal("ошибка захвата превращена в обычный пропуск")
			}
			if due.Reason != test.wantReason {
				t.Fatalf("Reason = %q, ожидалось %q", due.Reason, test.wantReason)
			}
			if due.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", due.CleanupFailed, test.wantCleanup)
			}
			if due.CleanupReason != test.wantCleanupReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", due.CleanupReason, test.wantCleanupReason)
			}
			for _, want := range test.wantErrs {
				if !errors.Is(err, want) {
					t.Fatalf("err = %v, потеряна причина %v", err, want)
				}
			}
			for _, want := range test.wantCleanupErrs {
				if !errors.Is(due.CleanupErr, want) {
					t.Fatalf("CleanupErr = %v, потеряна причина %v", due.CleanupErr, want)
				}
			}
			if !test.wantCleanup && due.CleanupErr != nil {
				t.Fatalf("CleanupErr = %v, ожидался nil", due.CleanupErr)
			}
		})
	}
}
