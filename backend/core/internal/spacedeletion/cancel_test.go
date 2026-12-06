package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// TestClassifyLocalCancellation проверяет уровень отдельной причины:
// context.Canceled/DeadlineExceeded самой операции при живых контекстах —
// повторяемая ошибка операции, а не отмена прохода. Отмена прохода
// определяется только снимком родительского контекста (design §5.1–§5.3).
func TestClassifyLocalCancellation(t *testing.T) {
	t.Parallel()

	wrappedCancel := fmt.Errorf("шаг: %w", context.Canceled)
	wrappedDeadline := fmt.Errorf("шаг: %w", context.DeadlineExceeded)

	tests := []struct {
		name      string
		parentErr error
		passErr   error
		err       error
		want      failureClass
	}{
		{"прямая локальная отмена", nil, nil, context.Canceled, failureTransient},
		{"обёрнутая локальная отмена", nil, nil, wrappedCancel, failureTransient},
		{"прямой локальный deadline", nil, nil, context.DeadlineExceeded, failureTransient},
		{"обёрнутый локальный deadline", nil, nil, wrappedDeadline, failureTransient},
		{"отмена родителя", context.Canceled, nil, context.Canceled, failureCancelled},
		{"собственный deadline родителя", context.DeadlineExceeded, context.DeadlineExceeded, context.DeadlineExceeded, failureCancelled},
		{"отмена родителя важнее локального deadline", context.Canceled, nil, context.DeadlineExceeded, failureCancelled},
		{"истёк PassTimeout", nil, context.DeadlineExceeded, errors.New("шаг"), failureTimeout},
		{"истёк PassTimeout при локальной отмене", nil, context.DeadlineExceeded, context.Canceled, failureTimeout},
		{"одновременно timeout и отмена родителя", context.Canceled, context.DeadlineExceeded, context.DeadlineExceeded, failureCancelled},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyPassFailure(test.parentErr, test.passErr, test.err); got != test.want {
				t.Fatalf("classifyPassFailure = %v, ожидалось %v", got, test.want)
			}
		})
	}
}

// TestPassFactsLocalCancellationMatrix проверяет агрегацию фактов прохода:
// локальная отмена шага не должна перекрывать первую ошибку, постоянную
// ошибку, PassTimeout или отмену родителя и должна оставаться повторяемой.
func TestPassFactsLocalCancellationMatrix(t *testing.T) {
	t.Parallel()

	transient := fmt.Errorf("%w: временная ошибка", ErrUnavailable)
	permanent := permanentData("нестабильный манифест")

	tests := []struct {
		name          string
		facts         passFacts
		stepErrors    []error
		wantOutcome   Outcome
		wantPurged    int
		wantFailed    int
		wantTrans     int
		wantRetryable bool
		wantErrIs     error
		wantErrNotIs  error
		wantCleanup   bool
		wantReason    string
	}{
		{
			name:          "локальная отмена без прогресса",
			facts:         passFacts{},
			stepErrors:    []error{context.Canceled},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name:          "локальная отмена после частичной очистки",
			facts:         passFacts{purged: 1, workObserved: true},
			stepErrors:    []error{context.Canceled},
			wantOutcome:   OutcomePartial,
			wantPurged:    1,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name:          "временная ошибка, затем локальная отмена",
			facts:         passFacts{},
			stepErrors:    []error{transient, context.Canceled},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrIs:     ErrUnavailable,
			wantErrNotIs:  context.Canceled,
		},
		{
			name:          "локальная отмена, затем постоянная ошибка",
			facts:         passFacts{},
			stepErrors:    []error{context.Canceled, permanent},
			wantOutcome:   OutcomePermanentFailure,
			wantRetryable: false,
			wantErrIs:     context.Canceled,
			wantErrNotIs:  errPermanentData,
		},
		{
			name:          "постоянная ошибка, затем локальная отмена",
			facts:         passFacts{},
			stepErrors:    []error{permanent, context.Canceled},
			wantOutcome:   OutcomePermanentFailure,
			wantRetryable: false,
			wantErrIs:     errPermanentData,
		},
		{
			name:          "локальная отмена, затем истечение PassTimeout",
			facts:         passFacts{passErr: context.DeadlineExceeded},
			stepErrors:    []error{context.Canceled},
			wantOutcome:   OutcomeTimeout,
			wantRetryable: true,
			wantErrIs:     context.DeadlineExceeded,
			wantErrNotIs:  context.Canceled,
		},
		{
			name:          "локальная отмена, затем отмена родителя",
			facts:         passFacts{parentErr: context.Canceled},
			stepErrors:    []error{context.Canceled},
			wantOutcome:   OutcomeCancelled,
			wantRetryable: false,
			wantErrIs:     context.Canceled,
		},
		{
			name:          "локальная отмена и cleanup failure без прогресса",
			facts:         passFacts{cleanupFailed: true, cleanupReason: "advisory_unlock_failed"},
			stepErrors:    []error{context.Canceled},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_failed",
		},
		{
			name:          "локальная отмена и cleanup failure после очистки",
			facts:         passFacts{purged: 1, workObserved: true, cleanupFailed: true, cleanupReason: "advisory_unlock_failed"},
			stepErrors:    []error{context.Canceled},
			wantOutcome:   OutcomePartial,
			wantPurged:    1,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_failed",
		},
		{
			name:          "отмена родителя и cleanup failure",
			facts:         passFacts{purged: 1, workObserved: true, parentErr: context.Canceled, cleanupFailed: true, cleanupReason: "advisory_unlock_failed"},
			wantOutcome:   OutcomeCancelled,
			wantPurged:    1,
			wantRetryable: false,
			wantErrIs:     context.Canceled,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_failed",
		},
		{
			// Deadline родителя утверждён как отмена. Публичный Err остаётся
			// нормализованным sentinel-ом отмены (design §5.6); исходная
			// причина родителя в Err не проецируется.
			name:          "собственный deadline родителя",
			facts:         passFacts{purged: 1, workObserved: true, parentErr: context.DeadlineExceeded},
			wantOutcome:   OutcomeCancelled,
			wantPurged:    1,
			wantRetryable: false,
			wantErrIs:     context.Canceled,
		},
		{
			name:          "timeout и cleanup failure",
			facts:         passFacts{purged: 1, workObserved: true, passErr: context.DeadlineExceeded, cleanupFailed: true, cleanupReason: "advisory_unlock_failed"},
			wantOutcome:   OutcomeTimeout,
			wantPurged:    1,
			wantRetryable: true,
			wantErrIs:     context.DeadlineExceeded,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_failed",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			facts := test.facts
			for _, err := range test.stepErrors {
				facts.recordError(err)
			}
			result := facts.result()

			if !result.Valid() {
				t.Fatalf("получен недопустимый Outcome %q", result.Outcome)
			}
			if result.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q", result.Outcome, test.wantOutcome)
			}
			if result.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", result.Purged, test.wantPurged)
			}
			if result.Failed != test.wantFailed {
				t.Fatalf("Failed = %d, ожидалось %d", result.Failed, test.wantFailed)
			}
			if result.Transitioned != test.wantTrans {
				t.Fatalf("Transitioned = %d, ожидалось %d", result.Transitioned, test.wantTrans)
			}
			if result.Retryable() != test.wantRetryable {
				t.Fatalf("Retryable() = %t, ожидалось %t", result.Retryable(), test.wantRetryable)
			}
			if test.wantErrIs != nil && !errors.Is(result.ResultError(), test.wantErrIs) {
				t.Fatalf("Err = %v, ожидалась причина %v", result.ResultError(), test.wantErrIs)
			}
			if test.wantErrNotIs != nil && errors.Is(result.ResultError(), test.wantErrNotIs) {
				t.Fatalf("Err = %v, не ожидалась причина %v", result.ResultError(), test.wantErrNotIs)
			}
			if result.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", result.CleanupFailed, test.wantCleanup)
			}
			if result.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", result.CleanupReason, test.wantReason)
			}
		})
	}
}

// TestProcessPassLocalCancellationWiring проверяет ту же семантику на рабочем
// пути processPass через passSteps и fake locker: реальные recordError,
// outcomeClass и result, без PostgreSQL и S3.
func TestProcessPassLocalCancellationWiring(t *testing.T) {
	t.Parallel()

	permanent := permanentData("нестабильный манифест")

	tests := []struct {
		name            string
		steps           *passSteps
		passTimeout     time.Duration
		parentCancelled bool
		release         *pgadvisory.ReleaseReport
		wantOutcome     Outcome
		wantPurged      int
		wantFailed      int
		wantRetryable   bool
		wantErrIs       error
		wantErrNotIs    error
		wantCleanup     bool
		wantReason      string
	}{
		{
			name: "локальная отмена запроса pending",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, context.Canceled },
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name: "локальная отмена запроса purging",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return nil, context.Canceled },
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name: "локальная отмена перехода",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return []string{"space-1"}, nil },
				purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
				transition: func(context.Context, string) (bool, error) { return false, context.Canceled },
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantFailed:    1,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name: "локальная отмена очистки",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return []string{"space-1"}, nil },
				purge:      func(context.Context, string) (bool, error) { return false, context.Canceled },
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantFailed:    1,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name: "одно очищено, второе локальная отмена",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return []string{"space-1", "space-2"}, nil },
				purge: func(_ context.Context, spaceID string) (bool, error) {
					if spaceID == "space-1" {
						return true, nil
					}
					return false, context.Canceled
				},
			},
			wantOutcome:   OutcomePartial,
			wantPurged:    1,
			wantFailed:    1,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
		},
		{
			name: "локальная отмена затем постоянная ошибка",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return []string{"space-1", "space-2"}, nil },
				purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
				transition: func(_ context.Context, spaceID string) (bool, error) {
					if spaceID == "space-1" {
						return false, context.Canceled
					}
					return false, permanent
				},
			},
			wantOutcome:   OutcomePermanentFailure,
			wantFailed:    2,
			wantRetryable: false,
			wantErrIs:     context.Canceled,
			wantErrNotIs:  errPermanentData,
		},
		{
			name:            "реальная отмена родителя",
			steps:           idleSteps(),
			parentCancelled: true,
			wantOutcome:     OutcomeCancelled,
			wantRetryable:   false,
			wantErrIs:       context.Canceled,
		},
		{
			name: "истечение PassTimeout",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return []string{"space-1"}, nil },
				purge: func(ctx context.Context, _ string) (bool, error) {
					<-ctx.Done()
					return false, nil
				},
			},
			passTimeout:   20 * time.Millisecond,
			wantOutcome:   OutcomeTimeout,
			wantRetryable: true,
			wantErrIs:     context.DeadlineExceeded,
		},
		{
			name: "cleanup failure после локальной отмены",
			steps: &passSteps{
				pendingIDs: func(context.Context) ([]string, error) { return nil, nil },
				purgingIDs: func(context.Context) ([]string, error) { return []string{"space-1"}, nil },
				purge:      func(context.Context, string) (bool, error) { return false, context.Canceled },
			},
			release: &pgadvisory.ReleaseReport{
				FailedKey:    export.ReconcileLockKey,
				HasFailedKey: true,
				UnlockFalse:  true,
				Excluded:     true,
				Reason:       pgadvisory.ReasonAdvisoryUnlockFalse,
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantFailed:    1,
			wantRetryable: true,
			wantErrIs:     context.Canceled,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_false",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := pgadvisory.ReleaseReport{OK: true}
			if test.release != nil {
				report = *test.release
			}
			service := acquiredService(report, test.steps, test.passTimeout)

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
			if result.Retryable() != test.wantRetryable {
				t.Fatalf("Retryable() = %t, ожидалось %t", result.Retryable(), test.wantRetryable)
			}
			if test.wantErrIs != nil && !errors.Is(result.ResultError(), test.wantErrIs) {
				t.Fatalf("Err = %v, ожидалась причина %v", result.ResultError(), test.wantErrIs)
			}
			if test.wantErrNotIs != nil && errors.Is(result.ResultError(), test.wantErrNotIs) {
				t.Fatalf("Err = %v, не ожидалась причина %v", result.ResultError(), test.wantErrNotIs)
			}
			if result.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", result.CleanupFailed, test.wantCleanup)
			}
			if result.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", result.CleanupReason, test.wantReason)
			}
		})
	}
}

// TestProcessPassParentDeadlineIsCancellation проверяет утверждённую
// владельцем 2026-12-03 семантику: завершение родительского контекста по
// собственному deadline — такая же невозможность продолжить работу, как и
// отмена. Исход — cancelled, ускоренный повтор запрещён, счётчики фактического
// прогресса сохраняются. Публичный Err остаётся нормализованным sentinel-ом
// отмены (design §5.6); исходная причина родителя (DeadlineExceeded) в Err не
// проецируется. Контекст создаётся уже истёкшим, без произвольных sleep.
func TestProcessPassParentDeadlineIsCancellation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		steps      *passSteps
		wantPurged int
	}{
		{
			name:  "deadline родителя без прогресса",
			steps: idleSteps(),
		},
		{
			name: "deadline родителя после прогресса",
			steps: purgingSteps("space-1", func(context.Context, string) (bool, error) {
				return true, nil
			}),
			wantPurged: 1,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			defer cancel()
			if !errors.Is(parent.Err(), context.DeadlineExceeded) {
				t.Fatalf("родительский контекст не завершился по deadline: %v", parent.Err())
			}

			result := acquiredService(pgadvisory.ReleaseReport{OK: true}, test.steps, time.Minute).
				processPass(parent, TriggerTick, 0, nil)

			if result.Outcome != OutcomeCancelled {
				t.Fatalf("Outcome = %q, ожидался cancelled", result.Outcome)
			}
			if result.Retryable() {
				t.Fatal("ускоренный повтор разрешён при завершении родителя по deadline")
			}
			if result.Purged != test.wantPurged {
				t.Fatalf("Purged = %d, ожидалось %d", result.Purged, test.wantPurged)
			}
			if !errors.Is(result.ResultError(), ErrUnavailable) {
				t.Fatalf("Err = %v, ожидалась ErrUnavailable", result.ResultError())
			}
			if !errors.Is(result.ResultError(), context.Canceled) {
				t.Fatalf("Err = %v, ожидался нормализованный sentinel отмены", result.ResultError())
			}
		})
	}
}
