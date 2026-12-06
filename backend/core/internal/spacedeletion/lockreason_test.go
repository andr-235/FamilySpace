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

// countedServiceWithAcquire возвращает сервис и счётчик циклов Acquire:
// успешный проход обязан выполнять ровно один цикл владения.
func countedServiceWithAcquire(result pgadvisory.AcquireResult,
	release lockRelease,
) (*Service, *int) {
	calls := 0
	service := &Service{
		acquireGuard: func(context.Context) (pgadvisory.AcquireResult, lockRelease) {
			calls++
			return result, release
		},
		wake: make(chan struct{}, 1),
	}
	return service, &calls
}

// expiredParent возвращает контекст, завершённый указанным способом. Пустое
// значение — живой родитель.
func expiredParent(kind string) (context.Context, context.CancelFunc) {
	switch kind {
	case "cancel":
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, func() {}
	case "deadline":
		return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	default:
		return context.WithCancel(context.Background())
	}
}

// TestLockPassCleanupDecisionMatrix проверяет решение о cleanup-отчёте на
// границе адаптера. Факт ошибки проверки остатков берётся из
// структурированного Reason: отмена родителя после успешного Close отчёт не
// создаёт, настоящая ошибка проверки сохраняется при любом состоянии родителя,
// а поздняя отмена не затирает cleanup-причину.
func TestLockPassCleanupDecisionMatrix(t *testing.T) {
	t.Parallel()

	checkErr := errors.New("residual check failed")
	closeErr := errors.New("close failed")
	pgErr := &pgconn.PgError{Code: "08006"}
	unlockFailed := failUnlockReport()

	tests := []struct {
		name              string
		result            pgadvisory.AcquireResult
		parent            string
		wantHasReport     bool
		wantOK            bool
		wantCleanupReason string
		wantCloseReason   string
		wantCaptureReason string
		wantErrs          []error
		wantNotErrs       []error
		wantCleanupErrs   []error
	}{
		{
			name: "отмена до получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			parent:            "cancel",
			wantCaptureReason: "context_cancelled",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "отмена после успешного предварительного исключения",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantCaptureReason: "context_cancelled",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "отмена после неуспешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			parent:            "cancel",
			wantHasReport:     true,
			wantOK:            true,
			wantCleanupReason: "advisory_connection_close_failed",
			wantCloseReason:   "advisory_connection_close_failed",
			wantCaptureReason: "context_cancelled",
			wantErrs:          []error{ErrUnavailable, context.Canceled, pgadvisory.ErrCloseFailed},
			wantNotErrs:       []error{errLockManagement},
			wantCleanupErrs:   []error{pgadvisory.ErrCloseFailed},
		},
		{
			name: "ошибка проверки остатков при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          checkErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantHasReport:     true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantCaptureReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков при отменённом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          checkErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantHasReport:     true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantCaptureReason: "context_cancelled",
			wantErrs:          []error{ErrUnavailable, context.Canceled, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков с context.Canceled при отменённом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantHasReport:     true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantCaptureReason: "context_cancelled",
			wantErrs:          []error{ErrUnavailable, context.Canceled, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков и ошибка Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          checkErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantHasReport:     true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantCloseReason:   "advisory_connection_close_failed",
			wantCaptureReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement, pgadvisory.ErrCloseFailed},
			wantCleanupErrs:   []error{pgadvisory.ErrCloseFailed},
		},
		{
			name: "ошибка пула после успешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantCaptureReason: "postgres_unavailable",
			wantErrs:          []error{ErrUnavailable},
			wantNotErrs:       []error{errLockManagement, pgadvisory.ErrCloseFailed},
		},
		{
			name: "ошибка пула после неуспешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantHasReport:     true,
			wantOK:            true,
			wantCleanupReason: "advisory_connection_close_failed",
			wantCloseReason:   "advisory_connection_close_failed",
			wantCaptureReason: "postgres_unavailable",
			wantErrs:          []error{ErrUnavailable, pgadvisory.ErrCloseFailed},
			wantNotErrs:       []error{errLockManagement},
			wantCleanupErrs:   []error{pgadvisory.ErrCloseFailed},
		},
		{
			name: "неизвестный результат команды захвата",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          checkErr,
				Key:          PurgeLockKey,
				HasKey:       true,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantHasReport:     true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantCaptureReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "отмена между захватами",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          context.Canceled,
				Key:          export.ReconcileLockKey,
				HasKey:       true,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantHasReport:     true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantCaptureReason: "context_cancelled",
			wantErrs:          []error{ErrUnavailable, context.Canceled, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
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
			wantHasReport:     true,
			wantCleanupReason: "advisory_unlock_failed",
			wantCaptureReason: "advisory_unlock_failed",
			wantErrs:          []error{ErrUnavailable, pgadvisory.ErrUnlockFailed},
			wantNotErrs:       []error{errLockManagement},
			wantCleanupErrs:   []error{pgadvisory.ErrUnlockFailed},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := expiredParent(test.parent)
			defer cancel()

			service, acquireCalls := countedServiceWithAcquire(test.result, nil)
			capture := service.lockPass(parent)

			if capture.acquired {
				t.Fatal("неуспешный захват объявлен acquired")
			}
			if *acquireCalls != 1 {
				t.Fatalf("Acquire вызван %d раз, ожидался один цикл", *acquireCalls)
			}
			if capture.hasReport != test.wantHasReport {
				t.Fatalf("hasReport = %t, ожидалось %t; отчёт %+v",
					capture.hasReport, test.wantHasReport, capture.report)
			}
			if test.wantHasReport {
				if capture.report.OK != test.wantOK {
					t.Fatalf("LockReport.OK = %t, ожидалось %t", capture.report.OK, test.wantOK)
				}
				if got := cleanupReason(capture.report); got != test.wantCleanupReason {
					t.Fatalf("cleanupReason = %q, ожидалось %q", got, test.wantCleanupReason)
				}
				if test.wantCloseReason != "" && capture.report.CloseReason != test.wantCloseReason {
					t.Fatalf("CloseReason = %q, ожидалось %q", capture.report.CloseReason, test.wantCloseReason)
				}
				for _, want := range test.wantCleanupErrs {
					if !errors.Is(capture.report.CleanupError(), want) {
						t.Fatalf("CleanupError = %v, потеряна причина %v", capture.report.CleanupError(), want)
					}
				}
			}
			if capture.err == nil {
				t.Fatal("capture.err = nil, ожидалась ошибка")
			}
			if got := lockCaptureReason(parent, capture.reason, capture.err); got != test.wantCaptureReason {
				t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.wantCaptureReason)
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

// TestProcessPassCleanupAndCancellationMatrix проверяет сквозную семантику D5:
// основной Outcome и основная причина подчиняются приоритету родителя, а
// CleanupFailed сохраняет факт настоящей ошибки управления блокировками.
func TestProcessPassCleanupAndCancellationMatrix(t *testing.T) {
	t.Parallel()

	checkErr := errors.New("residual check failed")
	closeErr := errors.New("close failed")
	pgErr := &pgconn.PgError{Code: "08006"}
	unlockFailed := failUnlockReport()

	tests := []struct {
		name              string
		result            pgadvisory.AcquireResult
		parent            string
		wantOutcome       Outcome
		wantCleanup       bool
		wantCleanupReason string
		wantRetryable     bool
		wantErrs          []error
		wantNotErrs       []error
	}{
		{
			name: "отмена до получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			parent:      "cancel",
			wantOutcome: OutcomeCancelled,
			wantErrs:    []error{ErrUnavailable, context.Canceled},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "отмена после успешного предварительного исключения",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:      "cancel",
			wantOutcome: OutcomeCancelled,
			wantErrs:    []error{ErrUnavailable, context.Canceled},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "отмена после неуспешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			parent:            "cancel",
			wantOutcome:       OutcomeCancelled,
			wantCleanup:       true,
			wantCleanupReason: "advisory_connection_close_failed",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          checkErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantOutcome:       OutcomeRetryableFailure,
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, errLockManagement},
		},
		{
			name: "ошибка проверки остатков при отменённом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          checkErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantOutcome:       OutcomeCancelled,
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
		},
		{
			name: "ошибка проверки остатков с context.Canceled при отменённом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantOutcome:       OutcomeCancelled,
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
		},
		{
			name: "локальная отмена при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrs:      []error{ErrUnavailable, context.Canceled, errLockManagement},
		},
		{
			name: "локальный deadline при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.DeadlineExceeded,
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrs:      []error{ErrUnavailable, context.DeadlineExceeded},
		},
		{
			name: "ошибка пула после успешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantOutcome:   OutcomeRetryableFailure,
			wantRetryable: true,
			wantErrs:      []error{ErrUnavailable},
			wantNotErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка пула после неуспешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			wantOutcome:       OutcomeRetryableFailure,
			wantCleanup:       true,
			wantCleanupReason: "advisory_connection_close_failed",
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, pgadvisory.ErrCloseFailed},
		},
		{
			name: "отмена между захватами",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          context.Canceled,
				Key:          export.ReconcileLockKey,
				HasKey:       true,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "cancel",
			wantOutcome:       OutcomeCancelled,
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, context.Canceled},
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
			wantOutcome:       OutcomeRetryableFailure,
			wantCleanup:       true,
			wantCleanupReason: "advisory_unlock_failed",
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, pgadvisory.ErrUnlockFailed},
			wantNotErrs:       []error{errLockManagement},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := expiredParent(test.parent)
			defer cancel()

			domainCalls := 0
			steps := &passSteps{
				pendingIDs: func(context.Context) ([]string, error) {
					domainCalls++
					return nil, nil
				},
				purgingIDs: func(context.Context) ([]string, error) {
					domainCalls++
					return nil, nil
				},
			}
			pass := newPassTestService(test.result, nil, steps, 0).
				processPass(parent, TriggerTick, 0, nil)

			if domainCalls != 0 {
				t.Fatalf("доменные шаги выполнены %d раз после неуспешного захвата", domainCalls)
			}
			if pass.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q (err=%v)", pass.Outcome, test.wantOutcome, pass.ResultError())
			}
			if pass.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", pass.CleanupFailed, test.wantCleanup)
			}
			if pass.CleanupReason != test.wantCleanupReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", pass.CleanupReason, test.wantCleanupReason)
			}
			if pass.Retryable() != test.wantRetryable {
				t.Fatalf("Retryable = %t, ожидалось %t", pass.Retryable(), test.wantRetryable)
			}
			if pass.Purged != 0 || pass.Failed != 0 || pass.Transitioned != 0 {
				t.Fatalf("счётчики = purged:%d failed:%d transitioned:%d, ожидались нули",
					pass.Purged, pass.Failed, pass.Transitioned)
			}
			if pass.ResultError() == nil {
				t.Fatal("ResultError = nil при неуспехе захвата")
			}
			for _, want := range test.wantErrs {
				if !errors.Is(pass.ResultError(), want) {
					t.Fatalf("ResultError = %v, потеряна причина %v", pass.ResultError(), want)
				}
			}
			for _, notWant := range test.wantNotErrs {
				if errors.Is(pass.ResultError(), notWant) {
					t.Fatalf("ResultError = %v, не ожидалась причина %v", pass.ResultError(), notWant)
				}
			}
		})
	}
}

// TestCheckDueReasonDistinguishesParentAndLocalDeadline проверяет D6 на уровне
// checkDue: завершение родителя по cancel или deadline даёт
// cancelled/context_cancelled, а настоящая ошибка проверки остатков сохраняет
// cleanup-факт. Собственный deadline операции проверяется отдельно в
// TestCheckDueOperationDeadlineIsLocalNotParentCancellation, потому что он
// требует реального ожидания dueCheckTimeout.
func TestCheckDueReasonDistinguishesParentAndLocalDeadline(t *testing.T) {
	t.Parallel()

	checkErr := errors.New("residual check failed")
	closeErr := errors.New("close failed")

	tests := []struct {
		name              string
		result            pgadvisory.AcquireResult
		parent            string
		wantReason        string
		wantCleanup       bool
		wantCleanupReason string
		wantErrs          []error
		wantNotErrs       []error
		wantCleanupErrs   []error
	}{
		{
			name: "отмена родителя до получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			parent:      "cancel",
			wantReason:  "context_cancelled",
			wantErrs:    []error{ErrUnavailable, context.Canceled},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "deadline родителя до первого Acquire",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.DeadlineExceeded,
			},
			parent:      "deadline",
			wantReason:  "context_cancelled",
			wantErrs:    []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "deadline родителя после успешного предварительного исключения",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.DeadlineExceeded,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:      "deadline",
			wantReason:  "context_cancelled",
			wantErrs:    []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "deadline родителя после неуспешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.DeadlineExceeded,
				CloseReports: []pgadvisory.CloseReport{{Err: closeErr, Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed}},
			},
			parent:            "deadline",
			wantReason:        "context_cancelled",
			wantCleanup:       true,
			wantCleanupReason: "advisory_connection_close_failed",
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded, pgadvisory.ErrCloseFailed},
			wantNotErrs:       []error{errLockManagement},
			wantCleanupErrs:   []error{pgadvisory.ErrCloseFailed},
		},
		{
			name: "deadline родителя после чистого второго соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.DeadlineExceeded,
			},
			parent:      "deadline",
			wantReason:  "context_cancelled",
			wantErrs:    []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs: []error{errLockManagement},
		},
		{
			name: "deadline родителя при настоящей ошибке проверки остатков",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.DeadlineExceeded,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:            "deadline",
			wantReason:        "context_cancelled",
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          checkErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantReason:        "advisory_acquire_unknown",
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantErrs:          []error{ErrUnavailable, errLockManagement},
			wantCleanupErrs:   []error{errLockManagement},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := expiredParent(test.parent)
			defer cancel()

			due, err := newPassTestService(test.result, nil, &passSteps{}, 0).
				checkDue(parent, "space-1")
			if err == nil {
				t.Fatal("checkDue вернул nil, ожидалась ошибка управления блокировками")
			}
			if due.Skipped {
				t.Fatal("ошибка захвата превращена в обычный пропуск")
			}
			if due.Reason != test.wantReason {
				t.Fatalf("due.Reason = %q, ожидалось %q", due.Reason, test.wantReason)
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
			for _, notWant := range test.wantNotErrs {
				if errors.Is(err, notWant) {
					t.Fatalf("err = %v, не ожидалась причина %v", err, notWant)
				}
			}
			for _, want := range test.wantCleanupErrs {
				if !errors.Is(due.CleanupErr, want) {
					t.Fatalf("CleanupErr = %v, потеряна причина %v", due.CleanupErr, want)
				}
			}

			transitioned, publicErr := newPassTestService(test.result, nil, &passSteps{}, 0).
				CheckDue(parent, "space-1")
			if transitioned {
				t.Fatal("CheckDue объявил переход при ошибке захвата")
			}
			if !errors.Is(publicErr, ErrUnavailable) {
				t.Fatalf("CheckDue err = %v, ожидалась ErrUnavailable", publicErr)
			}
		})
	}
}

// TestCheckDueOperationDeadlineIsLocalNotParentCancellation фиксирует проводку
// D6 и этап M2 на уровне checkDue: классификатору передаётся исходный
// родительский контекст, а структурированная причина отказа пула сохраняется.
// Родитель остаётся живым, истекает только dueCheckTimeout. Без причины отказа
// пула это локальный deadline (advisory_acquire_unknown); при фактическом
// отказе пула — postgres_unavailable. Подмена родителя производным контекстом
// даёт context_cancelled и обнаруживается тестом.
func TestCheckDueOperationDeadlineIsLocalNotParentCancellation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reason pgadvisory.Reason
		want   string
	}{
		{name: "deadline до обращения к пулу", want: "advisory_acquire_unknown"},
		{name: "deadline во время получения соединения", reason: pgadvisory.ReasonPostgresUnavailable, want: "postgres_unavailable"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			service := &Service{
				passSteps: &passSteps{},
				acquireGuard: func(ctx context.Context) (pgadvisory.AcquireResult, lockRelease) {
					<-ctx.Done()
					return pgadvisory.AcquireResult{
						Outcome: pgadvisory.AcquireFailed,
						Err:     ctx.Err(),
						Reason:  test.reason,
					}, nil
				},
			}

			parent := context.Background()
			due, err := service.checkDue(parent, "space-1")
			if err == nil {
				t.Fatal("checkDue вернул nil при истечении deadline операции")
			}
			if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v, ожидалась ErrUnavailable с context.DeadlineExceeded", err)
			}
			if parent.Err() != nil {
				t.Fatalf("родитель завершился: %v", parent.Err())
			}
			if due.Reason != test.want {
				t.Fatalf("due.Reason = %q, ожидалось %q", due.Reason, test.want)
			}
			if due.Skipped || due.Transitioned {
				t.Fatalf("due = %+v, ожидался отказ без перехода", due)
			}
		})
	}
}

// TestLocalDeadlineIsNotParentCancellation проверяет границу, недостижимую
// через CheckDue без реального ожидания пяти секунд: собственный deadline
// производного контекста при живом родителе не становится context_cancelled и
// не выдаёт себя за недоступность PostgreSQL.
func TestLocalDeadlineIsNotParentCancellation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ctx     func() (context.Context, context.CancelFunc)
		result  pgadvisory.AcquireResult
		wantErr error
	}{
		{
			name: "локальный deadline",
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.DeadlineExceeded,
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "локальная отмена",
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, func() {}
			},
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.Canceled,
			},
			wantErr: context.Canceled,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			local, cancel := test.ctx()
			defer cancel()

			capture := adaptAcquireResult(local, test.result, nil)
			if capture.err == nil {
				t.Fatal("capture.err = nil, ожидалась ошибка")
			}
			if !errors.Is(capture.err, test.wantErr) {
				t.Fatalf("err = %v, потеряна причина %v", capture.err, test.wantErr)
			}
			got := lockCaptureReason(context.Background(), capture.reason, capture.err)
			if got != "advisory_acquire_unknown" {
				t.Fatalf("lockCaptureReason = %q, ожидалось advisory_acquire_unknown", got)
			}
			if got == "context_cancelled" {
				t.Fatal("локальная причина классифицирована как завершение родителя")
			}
		})
	}
}

// TestPassTimeoutAndParentPriority проверяет различение собственного
// PassTimeout и завершения родителя: родитель имеет приоритет, а истечение
// PassTimeout при живом родителе остаётся timeout с ускоренным повтором.
func TestPassTimeoutAndParentPriority(t *testing.T) {
	t.Parallel()

	blockingSteps := func() *passSteps {
		return &passSteps{
			pendingIDs: func(ctx context.Context) ([]string, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
	}

	tests := []struct {
		name          string
		parent        string
		timeout       time.Duration
		wantOutcome   Outcome
		wantErr       error
		wantRetryable bool
	}{
		{
			name:          "PassTimeout при живом родителе",
			timeout:       10 * time.Millisecond,
			wantOutcome:   OutcomeTimeout,
			wantErr:       context.DeadlineExceeded,
			wantRetryable: true,
		},
		{
			name:          "завершение родителя одновременно с PassTimeout",
			parent:        "cancel",
			timeout:       time.Nanosecond,
			wantOutcome:   OutcomeCancelled,
			wantErr:       context.Canceled,
			wantRetryable: false,
		},
		{
			name:          "deadline родителя одновременно с PassTimeout",
			parent:        "deadline",
			timeout:       time.Nanosecond,
			wantOutcome:   OutcomeCancelled,
			wantErr:       context.Canceled,
			wantRetryable: false,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := expiredParent(test.parent)
			defer cancel()

			release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
			pass := newPassTestService(
				pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired},
				release.release, blockingSteps(), test.timeout,
			).processPass(parent, TriggerTick, 0, nil)

			if pass.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q (err=%v)", pass.Outcome, test.wantOutcome, pass.ResultError())
			}
			if !errors.Is(pass.ResultError(), test.wantErr) {
				t.Fatalf("ResultError = %v, потеряна причина %v", pass.ResultError(), test.wantErr)
			}
			if !errors.Is(pass.ResultError(), ErrUnavailable) {
				t.Fatalf("ResultError = %v, потеряна ErrUnavailable", pass.ResultError())
			}
			if pass.Retryable() != test.wantRetryable {
				t.Fatalf("Retryable = %t, ожидалось %t", pass.Retryable(), test.wantRetryable)
			}
			if pass.CleanupFailed {
				t.Fatal("CleanupFailed = true при успешном освобождении")
			}
			if release.calls != 1 {
				t.Fatalf("Release вызван %d раз, ожидалось однократное терминальное освобождение", release.calls)
			}
		})
	}
}

// TestProcessPassSuccessReleasesOnce фиксирует чистый путь: захват и
// освобождение выполняются по одному разу, cleanup не заявляется.
func TestProcessPassSuccessReleasesOnce(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	service, acquireCalls := countedServiceWithAcquire(
		pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired}, release.release,
	)
	service.passSteps = idleSteps()
	service.options = DefaultOptions()
	service.now = time.Now

	pass := service.processPass(context.Background(), TriggerTick, 0, nil)
	if pass.Outcome != OutcomeNoWork {
		t.Fatalf("Outcome = %q, ожидался %q", pass.Outcome, OutcomeNoWork)
	}
	if pass.CleanupFailed || pass.CleanupReason != "" {
		t.Fatalf("cleanup = %t/%q, ожидался чистый проход", pass.CleanupFailed, pass.CleanupReason)
	}
	if *acquireCalls != 1 || release.calls != 1 {
		t.Fatalf("Acquire=%d Release=%d, ожидалось по одному вызову", *acquireCalls, release.calls)
	}
}

// TestPoolFailureClassificationMatrix проверяет M2 на границе адаптера,
// checkDue и processPass. Фактический отказ пула сохраняет
// postgres_unavailable даже при context.Canceled/DeadlineExceeded внутри
// цепочки; завершение родителя и самостоятельные cleanup-причины имеют
// приоритет, а ошибка проверки остатков и неизвестный захват остаются
// advisory_acquire_unknown. Отдельные строки различают этап истечения
// локального deadline: до обращения к пулу и во время получения соединения.
func TestPoolFailureClassificationMatrix(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("close failed")
	deadlineErr := fmt.Errorf("pool acquire: %w", context.DeadlineExceeded)
	canceledErr := fmt.Errorf("pool acquire: %w", context.Canceled)
	wrappedDeadlineErr := fmt.Errorf("outer: %w", deadlineErr)

	tests := []struct {
		name              string
		result            pgadvisory.AcquireResult
		parent            string
		operationExpired  bool
		wantCaptureReason pgadvisory.Reason
		wantDueReason     string
		wantOutcome       Outcome
		wantCleanup       bool
		wantCleanupReason string
		wantRetryable     bool
		wantErrs          []error
		wantNotErrs       []error
	}{
		{
			name: "отказ пула с DeadlineExceeded при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     deadlineErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "postgres_unavailable",
			wantOutcome:       OutcomeRetryableFailure,
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "отказ пула с Canceled при живом родителе",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     canceledErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "postgres_unavailable",
			wantOutcome:       OutcomeRetryableFailure,
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.Canceled},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "обёрнутая ошибка пула с DeadlineExceeded",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     wrappedDeadlineErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "postgres_unavailable",
			wantOutcome:       OutcomeRetryableFailure,
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "ошибка проверки остатков с DeadlineExceeded",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          deadlineErr,
				Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantCaptureReason: pgadvisory.ReasonAdvisoryAcquireUnknown,
			wantDueReason:     "advisory_acquire_unknown",
			wantOutcome:       OutcomeRetryableFailure,
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded, errLockManagement},
		},
		{
			name: "неизвестный захват с DeadlineExceeded",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          deadlineErr,
				Key:          PurgeLockKey,
				HasKey:       true,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantDueReason:     "advisory_acquire_unknown",
			wantOutcome:       OutcomeRetryableFailure,
			wantCleanup:       true,
			wantCleanupReason: "advisory_acquire_unknown",
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded, errLockManagement},
		},
		{
			name: "завершение родителя одновременно с отказом пула",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     deadlineErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			parent:            "cancel",
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "context_cancelled",
			wantOutcome:       OutcomeCancelled,
			wantRetryable:     false,
			wantErrs:          []error{ErrUnavailable, context.Canceled},
		},
		{
			name: "отказ пула после успешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          deadlineErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "postgres_unavailable",
			wantOutcome:       OutcomeRetryableFailure,
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "отказ пула после неуспешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     deadlineErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{{
					Err:    closeErr,
					Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
				}},
			},
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "postgres_unavailable",
			wantOutcome:       OutcomeRetryableFailure,
			wantCleanup:       true,
			wantCleanupReason: "advisory_connection_close_failed",
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded, pgadvisory.ErrCloseFailed},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "локальный deadline до обращения к пулу",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.DeadlineExceeded,
			},
			operationExpired: true,
			wantDueReason:    "advisory_acquire_unknown",
			wantOutcome:      OutcomeRetryableFailure,
			wantRetryable:    true,
			wantErrs:         []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs:      []error{errLockManagement},
		},
		{
			name: "локальный deadline во время получения соединения",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     deadlineErr,
				Reason:  pgadvisory.ReasonPostgresUnavailable,
			},
			operationExpired:  true,
			wantCaptureReason: pgadvisory.ReasonPostgresUnavailable,
			wantDueReason:     "postgres_unavailable",
			wantOutcome:       OutcomeRetryableFailure,
			wantRetryable:     true,
			wantErrs:          []error{ErrUnavailable, context.DeadlineExceeded},
			wantNotErrs:       []error{errLockManagement},
		},
		{
			name: "D5: отмена после успешного предварительного Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          context.Canceled,
				CloseReports: []pgadvisory.CloseReport{{}},
			},
			parent:        "cancel",
			wantDueReason: "context_cancelled",
			wantOutcome:   OutcomeCancelled,
			wantErrs:      []error{ErrUnavailable, context.Canceled},
			wantNotErrs:   []error{errLockManagement},
		},
		{
			name: "D6: завершение родителя по deadline",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireFailed,
				Err:     context.DeadlineExceeded,
			},
			parent:        "deadline",
			wantDueReason: "context_cancelled",
			wantOutcome:   OutcomeCancelled,
			wantErrs:      []error{ErrUnavailable, context.Canceled},
			wantNotErrs:   []error{errLockManagement},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			parent, cancelParent := expiredParent(test.parent)
			defer cancelParent()

			operation := context.Background()
			if test.operationExpired {
				operation, cancelParent = expiredParent("deadline")
				defer cancelParent()
			}

			capture := adaptAcquireResult(operation, test.result, nil)
			if capture.acquired {
				t.Fatal("неуспешный захват объявлен acquired")
			}
			if got := lockCaptureReason(parent, capture.reason, capture.err); got != test.wantDueReason {
				t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.wantDueReason)
			}
			if capture.reason != test.wantCaptureReason {
				t.Fatalf("capture.reason = %q, ожидалось %q", capture.reason, test.wantCaptureReason)
			}

			// Строки с истёкшим контекстом операции проверяют этап
			// возникновения ошибки на адаптере. Повторный processPass
			// создал бы собственный живой passCtx и не воспроизвёл этап.
			if test.operationExpired {
				return
			}

			pass := newPassTestService(test.result, nil, idleSteps(), 0).
				processPass(parent, TriggerTick, 0, nil)
			if pass.Outcome != test.wantOutcome {
				t.Fatalf("Outcome = %q, ожидался %q (err=%v)", pass.Outcome, test.wantOutcome, pass.ResultError())
			}
			if pass.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", pass.CleanupFailed, test.wantCleanup)
			}
			if pass.CleanupReason != test.wantCleanupReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", pass.CleanupReason, test.wantCleanupReason)
			}
			if pass.Retryable() != test.wantRetryable {
				t.Fatalf("Retryable = %t, ожидалось %t", pass.Retryable(), test.wantRetryable)
			}
			for _, want := range test.wantErrs {
				if !errors.Is(pass.ResultError(), want) {
					t.Fatalf("ResultError = %v, потеряна причина %v", pass.ResultError(), want)
				}
			}
			for _, notWant := range test.wantNotErrs {
				if errors.Is(pass.ResultError(), notWant) {
					t.Fatalf("ResultError = %v, не ожидалась причина %v", pass.ResultError(), notWant)
				}
			}
			if test.wantCleanup {
				for _, want := range test.wantErrs {
					if !errors.Is(capture.report.CleanupError(), want) &&
						(want == errLockManagement || want == pgadvisory.ErrCloseFailed) {
						t.Fatalf("CleanupError = %v, потеряна причина %v", capture.report.CleanupError(), want)
					}
				}
			}
		})
	}
}

// TestCleanupReasonKeepsPrimaryCause фиксирует приоритет первичной
// cleanup-причины: unlock остаётся главным, бюджет и Close его не подменяют.
func TestCleanupReasonKeepsPrimaryCause(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("close failed")
	unlockErr := errors.New("unlock failed")

	tests := []struct {
		name   string
		report LockReport
		want   string
	}{
		{
			name: "unlock false с ошибкой Close и исчерпанием бюджета",
			report: LockReport{
				UnlockFalse:     true,
				CloseError:      closeErr,
				BudgetExhausted: true,
			},
			want: "advisory_unlock_false",
		},
		{
			name: "ошибка unlock с ошибкой Close и исчерпанием бюджета",
			report: LockReport{
				UnlockError:     unlockErr,
				CloseError:      closeErr,
				BudgetExhausted: true,
			},
			want: "advisory_unlock_failed",
		},
		{
			name: "исчерпание бюджета с ошибкой Close",
			report: LockReport{
				CloseError:      closeErr,
				BudgetExhausted: true,
			},
			want: "advisory_cleanup_budget_exhausted",
		},
		{
			name:   "только ошибка Close",
			report: LockReport{CloseError: closeErr},
			want:   "advisory_connection_close_failed",
		},
		{
			name:   "успешное освобождение",
			report: LockReport{OK: true},
			want:   "",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := cleanupReason(test.report); got != test.want {
				t.Fatalf("cleanupReason = %q, ожидалось %q", got, test.want)
			}
		})
	}

	combined := LockReport{UnlockError: unlockErr, CloseError: closeErr, BudgetExhausted: true}
	cause := combined.CleanupError()
	for _, want := range []error{ErrUnavailable, pgadvisory.ErrUnlockFailed, pgadvisory.ErrCloseFailed, pgadvisory.ErrCleanupBudgetExhausted} {
		if !errors.Is(cause, want) {
			t.Fatalf("CleanupError = %v, потеряна причина %v", cause, want)
		}
	}
}

// TestProcessPassReasonKeepsPrimaryCause — регрессия D1 задачи 5.2: первичная
// причина отказа захвата не перезаписывается вторичной cleanup-ошибкой в
// фактически записанном терминальном событии. Cleanup-причины остаются
// доступны через типизированный отчёт и errors.Is. Матрица покрывает отказ
// пула, неизвестный и доказанный отказ захвата, а также приоритет
// unlock → бюджет → Close внутри cleanup.
func TestProcessPassReasonKeepsPrimaryCause(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("close failed")
	unlockErr := errors.New("unlock failed")
	pgErr := &pgconn.PgError{Code: "08006"}

	closeReport := pgadvisory.CloseReport{
		Err:    closeErr,
		Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}
	unlockFailed := failUnlockReport()
	unlockFalseTriple := pgadvisory.ReleaseReport{
		FailedKey:       export.ReconcileLockKey,
		HasFailedKey:    true,
		UnlockFalse:     true,
		Excluded:        true,
		BudgetExhausted: true,
		CloseError:      closeErr,
		Reason:          pgadvisory.ReasonAdvisoryUnlockFalse,
		CloseReason:     pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}
	unlockTriple := pgadvisory.ReleaseReport{
		FailedKey:       export.ReconcileLockKey,
		HasFailedKey:    true,
		UnlockError:     unlockErr,
		Excluded:        true,
		BudgetExhausted: true,
		CloseError:      closeErr,
		Reason:          pgadvisory.ReasonAdvisoryUnlockFailed,
		CloseReason:     pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}
	budgetClose := pgadvisory.ReleaseReport{
		FailedKey:       export.ReconcileLockKey,
		HasFailedKey:    true,
		Excluded:        true,
		BudgetExhausted: true,
		CloseError:      closeErr,
		Reason:          pgadvisory.ReasonAdvisoryCleanupBudgetExhausted,
		CloseReason:     pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}
	closeOnly := pgadvisory.ReleaseReport{
		FailedKey:    export.ReconcileLockKey,
		HasFailedKey: true,
		Excluded:     true,
		CloseError:   closeErr,
		Reason:       pgadvisory.ReasonAdvisoryConnectionCloseFailed,
		CloseReason:  pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}

	releaseFailure := func(report pgadvisory.ReleaseReport) pgadvisory.AcquireResult {
		return pgadvisory.AcquireResult{
			Outcome: pgadvisory.AcquireFailed,
			Busy:    true,
			Key:     export.ReconcileLockKey,
			HasKey:  true,
			Release: &report,
			Err:     report.Err(),
			Reason:  report.Reason,
		}
	}

	tests := []struct {
		name        string
		result      pgadvisory.AcquireResult
		wantReason  string
		wantCleanup string
		wantErrs    []error
	}{
		{
			name: "отказ пула и ошибка Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgErr,
				Reason:       pgadvisory.ReasonPostgresUnavailable,
				CloseReports: []pgadvisory.CloseReport{closeReport},
			},
			wantReason:  reasonPostgresUnavailable,
			wantCleanup: reasonAdvisoryConnectionCloseFailed,
			wantErrs: []error{ErrUnavailable, errPostgresUnavailable,
				pgadvisory.ErrCloseFailed},
		},
		{
			name: "неизвестный результат захвата и ошибка Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireUnknown,
				Err:          errors.New("команда захвата не подтверждена"),
				Key:          PurgeLockKey,
				HasKey:       true,
				CloseReports: []pgadvisory.CloseReport{closeReport},
			},
			wantReason:  reasonAdvisoryAcquireUnknown,
			wantCleanup: reasonAdvisoryAcquireUnknown,
			wantErrs: []error{ErrUnavailable, errLockManagement,
				pgadvisory.ErrCloseFailed},
		},
		{
			name: "неизвестный результат захвата и ошибка unlock",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireUnknown,
				Err:     errors.New("команда захвата не подтверждена"),
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &unlockFailed,
				Reason:  unlockFailed.Reason,
			},
			wantReason:  reasonAdvisoryAcquireUnknown,
			wantCleanup: reasonAdvisoryUnlockFailed,
			wantErrs: []error{ErrUnavailable, errLockManagement,
				pgadvisory.ErrUnlockFailed},
		},
		{
			name: "доказанный отказ захвата и ошибка Close",
			result: pgadvisory.AcquireResult{
				Outcome:      pgadvisory.AcquireFailed,
				Err:          pgadvisory.ErrNoKeys,
				CloseReports: []pgadvisory.CloseReport{closeReport},
			},
			wantReason:  reasonAdvisoryAcquireFailed,
			wantCleanup: reasonAdvisoryConnectionCloseFailed,
			wantErrs: []error{ErrUnavailable, pgadvisory.ErrNoKeys,
				pgadvisory.ErrCloseFailed},
		},
		{
			name:        "unlock failure, исчерпание бюджета и ошибка Close",
			result:      releaseFailure(unlockTriple),
			wantReason:  reasonAdvisoryUnlockFailed,
			wantCleanup: reasonAdvisoryUnlockFailed,
			wantErrs: []error{ErrUnavailable, pgadvisory.ErrUnlockFailed,
				pgadvisory.ErrCleanupBudgetExhausted, pgadvisory.ErrCloseFailed},
		},
		{
			name:        "unlock false, исчерпание бюджета и ошибка Close",
			result:      releaseFailure(unlockFalseTriple),
			wantReason:  reasonAdvisoryUnlockFalse,
			wantCleanup: reasonAdvisoryUnlockFalse,
			wantErrs: []error{ErrUnavailable, pgadvisory.ErrUnlockFalse,
				pgadvisory.ErrCleanupBudgetExhausted, pgadvisory.ErrCloseFailed},
		},
		{
			name:        "исчерпание бюджета и ошибка Close",
			result:      releaseFailure(budgetClose),
			wantReason:  reasonAdvisoryCleanupBudgetExhausted,
			wantCleanup: reasonAdvisoryCleanupBudgetExhausted,
			wantErrs: []error{ErrUnavailable, pgadvisory.ErrCleanupBudgetExhausted,
				pgadvisory.ErrCloseFailed},
		},
		{
			name:        "только ошибка Close",
			result:      releaseFailure(closeOnly),
			wantReason:  reasonAdvisoryConnectionCloseFailed,
			wantCleanup: reasonAdvisoryConnectionCloseFailed,
			wantErrs:    []error{ErrUnavailable, pgadvisory.ErrCloseFailed},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			logger, logs := newJSONLogCapture()
			pass := newPassTestService(test.result, nil, idleSteps(), 0).
				processPass(context.Background(), TriggerTick, 0, logger)

			if pass.Outcome != OutcomeRetryableFailure {
				t.Fatalf("Outcome = %q, ожидался %q (err=%v)",
					pass.Outcome, OutcomeRetryableFailure, pass.ResultError())
			}
			if !pass.CleanupFailed {
				t.Fatal("CleanupFailed = false при неуспешном cleanup")
			}
			if pass.CleanupReason != test.wantCleanup {
				t.Fatalf("CleanupReason = %q, ожидалось %q",
					pass.CleanupReason, test.wantCleanup)
			}
			for _, want := range test.wantErrs {
				if !errors.Is(pass.ResultError(), want) {
					t.Fatalf("ResultError = %v, потеряна причина %v",
						pass.ResultError(), want)
				}
			}

			incomplete := singleRecord(t, parseLogRecords(t, logs), purgeEventPassIncomplete)
			if incomplete["reason"] != test.wantReason {
				t.Fatalf("reason = %v, ожидалась первичная категория %q",
					incomplete["reason"], test.wantReason)
			}
			if incomplete["level"] != "WARN" {
				t.Fatalf("level = %v, ожидался WARN", incomplete["level"])
			}
			if incomplete["outcome"] != string(OutcomeRetryableFailure) {
				t.Fatalf("outcome = %v, ожидался %q",
					incomplete["outcome"], OutcomeRetryableFailure)
			}
			assertNoForbiddenLogData(t, logs.String())
		})
	}
}
