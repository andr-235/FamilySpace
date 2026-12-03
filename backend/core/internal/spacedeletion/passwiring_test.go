package spacedeletion

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/export"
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

func newPassTestService(locker passLocker, steps *passSteps, timeout time.Duration) *Service {
	options := DefaultOptions()
	if timeout > 0 {
		options.PassTimeout = timeout
	}
	return &Service{
		acquireLocker: func(context.Context) (passLocker, error) { return locker, nil },
		passSteps:     steps,
		options:       options,
		now:           time.Now,
	}
}

func acquireAlways(int64) (bool, error) { return true, nil }
func releaseAlways(int64) (bool, error) { return true, nil }

// TestProcessPassCleanupWiring проверяет фактическую проводку cleanup от
// release() через mergeCleanup() в PassResult на пути processPass. Fake locker
// доказывает передачу отчёта, но не серверное освобождение блокировки.
func TestProcessPassCleanupWiring(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		try             func(int64) (bool, error)
		unlock          func(int64) (bool, error)
		steps           *passSteps
		passTimeout     time.Duration
		parentCancelled bool
		wantOutcome     Outcome
		wantPurged      int
		wantFailed      int
		wantCleanup     bool
		wantReason      string
		wantErrIs       error
		wantUnlockCalls int
		wantReleased    int
	}{
		{
			name:            "успешный захват и успешный cleanup",
			try:             acquireAlways,
			unlock:          releaseAlways,
			steps:           idleSteps(),
			wantOutcome:     OutcomeNoWork,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
		{
			name: "ошибка освобождения при отсутствии работы",
			try:  acquireAlways,
			unlock: func(key int64) (bool, error) {
				if key == export.ReconcileLockKey {
					return false, errors.New("unlock failed")
				}
				return true, nil
			},
			steps:           idleSteps(),
			wantOutcome:     OutcomeRetryableFailure,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_failed",
			wantErrIs:       ErrUnavailable,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
		{
			name: "Unlock вернул false",
			try:  acquireAlways,
			unlock: func(key int64) (bool, error) {
				return key != export.ReconcileLockKey, nil
			},
			steps:           idleSteps(),
			wantOutcome:     OutcomeRetryableFailure,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_false",
			wantErrIs:       ErrUnavailable,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
		{
			name: "ReconcileLockKey занят, первый ключ освобождён",
			try: func(key int64) (bool, error) {
				return key == PurgeLockKey, nil
			},
			unlock:          releaseAlways,
			steps:           idleSteps(),
			wantOutcome:     OutcomeSkippedReconcileLock,
			wantUnlockCalls: 1,
			wantReleased:    1,
		},
		{
			name: "ReconcileLockKey занят, освобождение первого ключа неуспешно",
			try: func(key int64) (bool, error) {
				return key == PurgeLockKey, nil
			},
			unlock: func(int64) (bool, error) {
				return false, errors.New("unlock failed")
			},
			steps:           idleSteps(),
			wantOutcome:     OutcomeRetryableFailure,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_failed",
			wantErrIs:       ErrUnavailable,
			wantUnlockCalls: 1,
			wantReleased:    1,
		},
		{
			name:   "Purged > 0, затем cleanup failure",
			try:    acquireAlways,
			unlock: func(key int64) (bool, error) { return key != export.ReconcileLockKey, nil },
			steps: purgingSteps("space-1", func(context.Context, string) (bool, error) {
				return true, nil
			}),
			wantOutcome:     OutcomePartial,
			wantPurged:      1,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_false",
			wantErrIs:       ErrUnavailable,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
		{
			name:   "Purged > 0 и успешный cleanup",
			try:    acquireAlways,
			unlock: releaseAlways,
			steps: purgingSteps("space-1", func(context.Context, string) (bool, error) {
				return true, nil
			}),
			wantOutcome:     OutcomeSucceeded,
			wantPurged:      1,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
		{
			name: "отмена родителя при cleanup failure",
			try:  acquireAlways,
			unlock: func(key int64) (bool, error) {
				if key == export.ReconcileLockKey {
					return false, errors.New("unlock failed")
				}
				return true, nil
			},
			steps: purgingSteps("space-1", func(context.Context, string) (bool, error) {
				return true, nil
			}),
			parentCancelled: true,
			wantOutcome:     OutcomeCancelled,
			wantPurged:      1,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_failed",
			wantErrIs:       context.Canceled,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
		{
			name: "timeout при cleanup failure",
			try:  acquireAlways,
			unlock: func(key int64) (bool, error) {
				if key == export.ReconcileLockKey {
					return false, errors.New("unlock failed")
				}
				return true, nil
			},
			steps: purgingSteps("space-1", func(ctx context.Context, _ string) (bool, error) {
				<-ctx.Done()
				return true, nil
			}),
			passTimeout:     20 * time.Millisecond,
			wantOutcome:     OutcomeTimeout,
			wantPurged:      1,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_failed",
			wantErrIs:       context.DeadlineExceeded,
			wantUnlockCalls: 2,
			wantReleased:    1,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			locker := &fakeLocker{tryFn: test.try, unlockFn: test.unlock}
			service := newPassTestService(locker, test.steps, test.passTimeout)

			ctx := context.Background()
			if test.parentCancelled {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelCtx
			}

			result := service.processPass(ctx, TriggerTick, 0, nil)

			if result.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", result.Outcome, test.wantOutcome)
			}
			if result.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", result.Purged, test.wantPurged)
			}
			if result.Failed != test.wantFailed {
				t.Fatalf("Failed = %d, ожидалось %d", result.Failed, test.wantFailed)
			}
			if result.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", result.CleanupFailed, test.wantCleanup)
			}
			if result.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", result.CleanupReason, test.wantReason)
			}
			if test.wantErrIs == nil {
				if result.ResultError() != nil {
					t.Fatalf("Err = %v, ожидался nil", result.ResultError())
				}
			} else if !errors.Is(result.ResultError(), test.wantErrIs) {
				t.Fatalf("Err = %v, ожидалась причина %v", result.ResultError(), test.wantErrIs)
			}
			if len(locker.unlockCalls) != test.wantUnlockCalls {
				t.Fatalf("unlock вызван %d раз, ожидалось %d: %v",
					len(locker.unlockCalls), test.wantUnlockCalls, locker.unlockCalls)
			}
			if locker.released != test.wantReleased {
				t.Fatalf("соединение возвращено %d раз, ожидалось %d",
					locker.released, test.wantReleased)
			}
		})
	}
}

// TestCheckDueCleanupWiring проверяет передачу cleanup failure из release()
// через mergeDueCleanup() в dueResult и публичный CheckDue.
func TestCheckDueCleanupWiring(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		transitioned    bool
		unlock          func(int64) (bool, error)
		wantTransition  bool
		wantCleanup     bool
		wantReason      string
		wantPublicErr   error
		wantUnlockCalls int
	}{
		{
			name:            "переход подтверждён и cleanup успешен",
			transitioned:    true,
			unlock:          releaseAlways,
			wantTransition:  true,
			wantUnlockCalls: 2,
		},
		{
			name:         "переход подтверждён, cleanup не подтверждён",
			transitioned: true,
			unlock: func(key int64) (bool, error) {
				if key == export.ReconcileLockKey {
					return false, errors.New("unlock failed")
				}
				return true, nil
			},
			wantTransition:  true,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_failed",
			wantPublicErr:   ErrUnavailable,
			wantUnlockCalls: 2,
		},
		{
			name:         "переход не подтверждён, cleanup не подтверждён",
			transitioned: false,
			unlock: func(int64) (bool, error) {
				return false, nil
			},
			wantTransition:  false,
			wantCleanup:     true,
			wantReason:      "advisory_unlock_false",
			wantPublicErr:   ErrUnavailable,
			wantUnlockCalls: 2,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			locker := &fakeLocker{tryFn: acquireAlways, unlockFn: test.unlock}
			steps := &passSteps{
				transition: func(context.Context, string) (bool, error) {
					return test.transitioned, nil
				},
			}
			service := newPassTestService(locker, steps, 0)

			due, err := service.checkDue(context.Background(), "space-1")
			if err != nil {
				t.Fatalf("checkDue вернул ошибку: %v", err)
			}
			if due.Transitioned != test.wantTransition {
				t.Fatalf("Transitioned = %t, ожидалось %t", due.Transitioned, test.wantTransition)
			}
			if due.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", due.CleanupFailed, test.wantCleanup)
			}
			if due.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", due.CleanupReason, test.wantReason)
			}
			if len(locker.unlockCalls) != test.wantUnlockCalls {
				t.Fatalf("unlock вызван %d раз, ожидалось %d: %v",
					len(locker.unlockCalls), test.wantUnlockCalls, locker.unlockCalls)
			}

			publicLocker := &fakeLocker{tryFn: acquireAlways, unlockFn: test.unlock}
			publicService := newPassTestService(publicLocker, steps, 0)
			transitioned, publicErr := publicService.CheckDue(context.Background(), "space-1")
			if transitioned != test.wantTransition {
				t.Fatalf("CheckDue = %t, ожидалось %t", transitioned, test.wantTransition)
			}
			if test.wantPublicErr == nil {
				if publicErr != nil {
					t.Fatalf("CheckDue вернул ошибку %v, ожидался nil", publicErr)
				}
			} else if !errors.Is(publicErr, test.wantPublicErr) {
				t.Fatalf("CheckDue вернул %v, ожидалась причина %v", publicErr, test.wantPublicErr)
			}
		})
	}
}

// TestProcessPassUsesSharedClassifier проверяет, что рабочий путь processPass
// классифицирует ошибки тем же классификатором, что и unit-тесты, и не
// определяет исход только по первой ошибке.
func TestProcessPassUsesSharedClassifier(t *testing.T) {
	t.Parallel()

	transient := unavailable(&pgconn.PgError{Code: "08006"})
	permanent := permanentData("нестабильный манифест")

	t.Run("временная ошибка общего запроса", func(t *testing.T) {
		t.Parallel()

		steps := &passSteps{pendingIDs: func(context.Context) ([]string, error) {
			return nil, transient
		}}
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, 0).processPass(context.Background(), TriggerTick, 0, nil)

		if result.Outcome != OutcomeRetryableFailure {
			t.Fatalf("Outcome = %q, ожидался retryable_failure", result.Outcome)
		}
		if result.Failed != 0 {
			t.Fatalf("Failed = %d, общая ошибка не должна создавать неуспешное пространство", result.Failed)
		}
		if !errors.Is(result.ResultError(), ErrUnavailable) {
			t.Fatalf("Err = %v, ожидалась ErrUnavailable", result.ResultError())
		}
	})

	t.Run("неизвестная ошибка", func(t *testing.T) {
		t.Parallel()

		steps := &passSteps{transition: func(context.Context, string) (bool, error) {
			return false, errors.New("неизвестно")
		}}
		steps.pendingIDs = func(context.Context) ([]string, error) { return []string{"space-1"}, nil }
		steps.purgingIDs = func(context.Context) ([]string, error) { return nil, nil }
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, 0).processPass(context.Background(), TriggerTick, 0, nil)

		if result.Outcome != OutcomeRetryableFailure {
			t.Fatalf("Outcome = %q, ожидался retryable_failure", result.Outcome)
		}
	})

	t.Run("временная ошибка, затем постоянная", func(t *testing.T) {
		t.Parallel()

		steps := &passSteps{
			pendingIDs: func(context.Context) ([]string, error) {
				return []string{"space-1", "space-2"}, nil
			},
			transition: func(_ context.Context, spaceID string) (bool, error) {
				if spaceID == "space-1" {
					return false, transient
				}
				return false, permanent
			},
			purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
		}
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, 0).processPass(context.Background(), TriggerTick, 0, nil)

		if result.Outcome != OutcomePermanentFailure {
			t.Fatalf("Outcome = %q, ожидался permanent_failure", result.Outcome)
		}
		if result.Failed != 2 {
			t.Fatalf("Failed = %d, ожидалось 2", result.Failed)
		}
		if !errors.Is(result.ResultError(), ErrUnavailable) {
			t.Fatalf("Err = %v, ожидалась первая ошибка", result.ResultError())
		}
	})

	t.Run("постоянная ошибка, затем отмена родителя", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		steps := &passSteps{
			pendingIDs: func(context.Context) ([]string, error) {
				return []string{"space-1"}, nil
			},
			transition: func(context.Context, string) (bool, error) {
				cancel()
				return false, permanent
			},
			purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
		}
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, 0).processPass(ctx, TriggerTick, 0, nil)

		if result.Outcome != OutcomeCancelled {
			t.Fatalf("Outcome = %q, ожидался cancelled", result.Outcome)
		}
		if !errors.Is(result.ResultError(), context.Canceled) {
			t.Fatalf("Err = %v, ожидалась отмена", result.ResultError())
		}
	})

	t.Run("собственный deadline операции при живом PassTimeout", func(t *testing.T) {
		t.Parallel()

		steps := &passSteps{pendingIDs: func(context.Context) ([]string, error) {
			return nil, context.DeadlineExceeded
		}}
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, time.Minute).processPass(context.Background(), TriggerTick, 0, nil)

		if result.Outcome != OutcomeRetryableFailure {
			t.Fatalf("Outcome = %q, ожидался retryable_failure, а не timeout", result.Outcome)
		}
	})

	t.Run("частичная очистка, затем timeout", func(t *testing.T) {
		t.Parallel()

		steps := purgingSteps("space-1", func(ctx context.Context, _ string) (bool, error) {
			<-ctx.Done()
			return true, nil
		})
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, 20*time.Millisecond).
			processPass(context.Background(), TriggerTick, 0, nil)

		if result.Outcome != OutcomeTimeout {
			t.Fatalf("Outcome = %q, ожидался timeout", result.Outcome)
		}
		if result.Purged != 1 {
			t.Fatalf("Purged = %d, ожидалось 1", result.Purged)
		}
	})

	t.Run("одновременные timeout и отмена", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		steps := &passSteps{pendingIDs: func(context.Context) ([]string, error) {
			return nil, context.DeadlineExceeded
		}}
		locker := &fakeLocker{tryFn: acquireAlways, unlockFn: releaseAlways}
		result := newPassTestService(locker, steps, time.Minute).
			processPass(ctx, TriggerTick, 0, nil)

		if result.Outcome != OutcomeCancelled {
			t.Fatalf("Outcome = %q, ожидался cancelled", result.Outcome)
		}
	})
}
