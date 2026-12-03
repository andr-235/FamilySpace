package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestOutcomeClosedSet(t *testing.T) {
	t.Parallel()

	want := map[Outcome]string{
		OutcomeNoWork:               "no_work",
		OutcomeSucceeded:            "succeeded",
		OutcomePartial:              "partial",
		OutcomeSkippedPurgeLock:     "skipped_purge_lock",
		OutcomeSkippedReconcileLock: "skipped_reconcile_lock",
		OutcomeRetryableFailure:     "retryable_failure",
		OutcomeTimeout:              "timeout",
		OutcomeCancelled:            "cancelled",
		OutcomePermanentFailure:     "permanent_failure",
	}
	if len(want) != 9 {
		t.Fatalf("ожидалось девять исходов, получено %d", len(want))
	}
	for outcome, value := range want {
		if string(outcome) != value {
			t.Fatalf("Outcome %q = %q, ожидалось %q", outcome, string(outcome), value)
		}
		if !outcome.valid() {
			t.Fatalf("исход %q не признан допустимым", outcome)
		}
	}
	if Outcome("").valid() {
		t.Fatal("нулевой Outcome признан допустимым")
	}
	if Outcome("unknown").valid() {
		t.Fatal("неизвестный Outcome признан допустимым")
	}
}

func TestPassResultRetryable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		outcome Outcome
		want    bool
	}{
		{OutcomeNoWork, false},
		{OutcomeSucceeded, false},
		{OutcomePartial, true},
		{OutcomeSkippedPurgeLock, true},
		{OutcomeSkippedReconcileLock, true},
		{OutcomeRetryableFailure, true},
		{OutcomeTimeout, true},
		{OutcomeCancelled, false},
		{OutcomePermanentFailure, false},
		{Outcome(""), false},
		{Outcome("unknown"), false},
	}
	for _, test := range tests {
		test := test
		t.Run(string(test.outcome), func(t *testing.T) {
			t.Parallel()
			if got := (PassResult{Outcome: test.outcome}).Retryable(); got != test.want {
				t.Fatalf("Retryable() = %t, ожидалось %t", got, test.want)
			}
		})
	}
}

// TestPassOutcomeMatrix покрывает все 17 смешанных ситуаций design §5.7 и
// проверяет приоритет, счётчики фактического прогресса и cleanup-контракт.
func TestPassOutcomeMatrix(t *testing.T) {
	t.Parallel()

	transient := fmt.Errorf("%w: временная ошибка", ErrUnavailable)
	permanent := permanentData("нестабильный манифест")

	tests := []struct {
		name          string
		facts         passFacts
		wantOutcome   Outcome
		wantPurged    int
		wantFailed    int
		wantTrans     int
		wantErrNil    bool
		wantIs        error
		wantErrText   string
		wantCleanup   bool
		wantReason    string
		wantRetryable bool
	}{
		{
			name:          "1 работа отсутствует",
			facts:         passFacts{},
			wantOutcome:   OutcomeNoWork,
			wantErrNil:    true,
			wantRetryable: false,
		},
		{
			name:          "2 все пространства очищены",
			facts:         passFacts{workObserved: true, purged: 1},
			wantOutcome:   OutcomeSucceeded,
			wantPurged:    1,
			wantErrNil:    true,
			wantRetryable: false,
		},
		{
			name:          "3 занят PurgeLockKey",
			facts:         passFacts{skip: OutcomeSkippedPurgeLock},
			wantOutcome:   OutcomeSkippedPurgeLock,
			wantErrNil:    true,
			wantRetryable: true,
		},
		{
			name:          "4 занят ReconcileLockKey",
			facts:         passFacts{skip: OutcomeSkippedReconcileLock},
			wantOutcome:   OutcomeSkippedReconcileLock,
			wantErrNil:    true,
			wantRetryable: true,
		},
		{
			name:          "5 PostgreSQL недоступен",
			facts:         passFacts{firstErr: transient, failed: 1, workObserved: true},
			wantOutcome:   OutcomeRetryableFailure,
			wantFailed:    1,
			wantIs:        ErrUnavailable,
			wantRetryable: true,
		},
		{
			name:          "6 S3 недоступен",
			facts:         passFacts{firstErr: transient, failed: 1, workObserved: true},
			wantOutcome:   OutcomeRetryableFailure,
			wantFailed:    1,
			wantIs:        ErrUnavailable,
			wantRetryable: true,
		},
		{
			name:          "7 постоянная ошибка данных",
			facts:         passFacts{firstErr: permanentData("ключ вне пространства"), permanentErr: permanentData("ключ вне пространства"), failed: 1, workObserved: true},
			wantOutcome:   OutcomePermanentFailure,
			wantFailed:    1,
			wantIs:        errPermanentData,
			wantRetryable: false,
		},
		{
			name:          "8 очищено одно, второе временная ошибка",
			facts:         passFacts{purged: 1, failed: 1, firstErr: transient, workObserved: true},
			wantOutcome:   OutcomePartial,
			wantPurged:    1,
			wantFailed:    1,
			wantIs:        ErrUnavailable,
			wantRetryable: true,
		},
		{
			name:          "9 очищено одно, второе постоянная ошибка",
			facts:         passFacts{purged: 1, failed: 1, firstErr: permanent, permanentErr: permanent, workObserved: true},
			wantOutcome:   OutcomePermanentFailure,
			wantPurged:    1,
			wantFailed:    1,
			wantIs:        errPermanentData,
			wantRetryable: false,
		},
		{
			name:          "10 частичный прогресс и timeout",
			facts:         passFacts{purged: 1, passErr: context.DeadlineExceeded, workObserved: true},
			wantOutcome:   OutcomeTimeout,
			wantPurged:    1,
			wantIs:        context.DeadlineExceeded,
			wantRetryable: true,
		},
		{
			name:          "11 частичный прогресс и отмена родителя",
			facts:         passFacts{purged: 1, parentErr: context.Canceled, workObserved: true},
			wantOutcome:   OutcomeCancelled,
			wantPurged:    1,
			wantIs:        context.Canceled,
			wantRetryable: false,
		},
		{
			name:          "12 timeout и отмена родителя одновременно",
			facts:         passFacts{purged: 1, parentErr: context.Canceled, passErr: context.DeadlineExceeded, workObserved: true},
			wantOutcome:   OutcomeCancelled,
			wantPurged:    1,
			wantIs:        context.Canceled,
			wantRetryable: false,
		},
		{
			name:          "13 ноль очищенных при ошибке",
			facts:         passFacts{firstErr: transient, failed: 1, workObserved: true},
			wantOutcome:   OutcomeRetryableFailure,
			wantFailed:    1,
			wantIs:        ErrUnavailable,
			wantRetryable: true,
		},
		{
			name:          "14 переход подтверждён, очистка не завершена",
			facts:         passFacts{transitioned: 1, incomplete: true, workObserved: true},
			wantOutcome:   OutcomeRetryableFailure,
			wantTrans:     1,
			wantIs:        errIncompleteWork,
			wantRetryable: true,
		},
		{
			name:          "15 ошибка освобождения после очистки",
			facts:         passFacts{purged: 1, workObserved: true, cleanupFailed: true, cleanupReason: "advisory_unlock_failed"},
			wantOutcome:   OutcomePartial,
			wantPurged:    1,
			wantIs:        ErrUnavailable,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_failed",
			wantRetryable: true,
		},
		{
			name:          "16 unlock вернул false",
			facts:         passFacts{workObserved: true, cleanupFailed: true, cleanupReason: "advisory_unlock_false"},
			wantOutcome:   OutcomeRetryableFailure,
			wantIs:        ErrUnavailable,
			wantCleanup:   true,
			wantReason:    "advisory_unlock_false",
			wantRetryable: true,
		},
		{
			name:          "17 Close исключённого соединения с ошибкой",
			facts:         passFacts{purged: 1, workObserved: true, cleanupFailed: true, cleanupReason: "advisory_connection_close_failed"},
			wantOutcome:   OutcomePartial,
			wantPurged:    1,
			wantIs:        ErrUnavailable,
			wantCleanup:   true,
			wantReason:    "advisory_connection_close_failed",
			wantRetryable: true,
		},
	}

	if len(tests) != 17 {
		t.Fatalf("ожидалось 17 ситуаций design §5.7, получено %d", len(tests))
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := test.facts.result()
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
			if test.wantErrNil {
				if result.ResultError() != nil {
					t.Fatalf("Err = %v, ожидался nil", result.ResultError())
				}
			} else if test.wantIs != nil {
				if !errors.Is(result.ResultError(), test.wantIs) {
					t.Fatalf("Err = %v, ожидалась причина %v", result.ResultError(), test.wantIs)
				}
			} else if test.wantErrText != "" {
				if result.ResultError() == nil || result.ResultError().Error() != test.wantErrText {
					t.Fatalf("Err = %v, ожидался %q", result.ResultError(), test.wantErrText)
				}
			}
			if result.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", result.CleanupFailed, test.wantCleanup)
			}
			if result.CleanupReason != test.wantReason {
				t.Fatalf("CleanupReason = %q, ожидалось %q", result.CleanupReason, test.wantReason)
			}
			if result.Retryable() != test.wantRetryable {
				t.Fatalf("Retryable() = %t, ожидалось %t", result.Retryable(), test.wantRetryable)
			}
		})
	}
}

func TestPassResultCounterBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		facts      passFacts
		wantPurged int
		wantFailed int
		wantTrans  int
	}{
		{"нули", passFacts{}, 0, 0, 0},
		{"одно очищенное", passFacts{purged: 1, workObserved: true}, 1, 0, 0},
		{"одна ошибка", passFacts{failed: 1, firstErr: ErrUnavailable}, 0, 1, 0},
		{"один переход", passFacts{transitioned: 1, incomplete: true}, 0, 0, 1},
		{"все единицы", passFacts{purged: 1, failed: 1, transitioned: 1, firstErr: ErrUnavailable}, 1, 1, 1},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := test.facts.result()
			if result.Purged != test.wantPurged || result.Failed != test.wantFailed ||
				result.Transitioned != test.wantTrans {
				t.Fatalf("счётчики = %d/%d/%d, ожидалось %d/%d/%d",
					result.Purged, result.Failed, result.Transitioned,
					test.wantPurged, test.wantFailed, test.wantTrans)
			}
		})
	}
}

func TestPassResultKeepsFirstError(t *testing.T) {
	t.Parallel()

	first := transientError("первая")
	second := permanentData("вторая")
	facts := passFacts{}
	facts.recordError(first)
	facts.recordError(second)

	result := facts.result()
	if !errors.Is(result.ResultError(), first) {
		t.Fatalf("Err = %v, ожидалась первая ошибка", result.ResultError())
	}
	if errors.Is(result.ResultError(), second) {
		t.Fatal("Err заменился второй ошибкой")
	}
	// Постоянная ошибка среди нескольких всё равно определяет исход.
	if result.Outcome != OutcomePermanentFailure {
		t.Fatalf("Outcome = %q, ожидался permanent_failure", result.Outcome)
	}
}

func TestPassResultIncompleteWithProgressIsPartial(t *testing.T) {
	t.Parallel()

	facts := passFacts{purged: 1, transitioned: 1, incomplete: true, workObserved: true}
	result := facts.result()

	if result.Outcome != OutcomePartial {
		t.Fatalf("Outcome = %q, ожидался partial", result.Outcome)
	}
	if result.Purged != 1 || result.Transitioned != 1 {
		t.Fatalf("прогресс потерян: %+v", result)
	}
	if !errors.Is(result.ResultError(), errIncompleteWork) {
		t.Fatalf("Err = %v, ожидалась незавершённая работа", result.ResultError())
	}
}

func TestPassFactsKeepsFailureClassesDistinct(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want failureClass
	}{
		{"временная PostgreSQL", &pgconn.PgError{Code: "08006"}, failureTransient},
		{"неизвестная", errors.New("неизвестно"), failureUnknown},
		{"постоянные данные", permanentData("нарушение"), failurePermanent},
		{"отмена", context.Canceled, failureTransient},
		{"управление блокировками", markLockManagement(errors.New("unlock")), failureLock},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			facts := passFacts{}
			facts.recordError(test.err)
			if facts.firstClass != test.want {
				t.Fatalf("класс первой ошибки = %v, ожидался %v", facts.firstClass, test.want)
			}
		})
	}
}

func TestPassResultKeepsProgressInHigherPriorityOutcomes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		facts passFacts
	}{
		{"timeout", passFacts{purged: 2, failed: 1, transitioned: 1, passErr: context.DeadlineExceeded}},
		{"cancelled", passFacts{purged: 2, failed: 1, transitioned: 1, parentErr: context.Canceled}},
		{"permanent", passFacts{purged: 2, failed: 1, transitioned: 1, firstErr: permanentData("x")}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := test.facts.result()
			if result.Purged != 2 || result.Failed != 1 || result.Transitioned != 1 {
				t.Fatalf("прогресс потерян: %+v", result)
			}
		})
	}
}

func TestPassResultUnknownOutcomeIsNotSuccess(t *testing.T) {
	t.Parallel()

	for _, result := range []PassResult{
		{},
		{Outcome: Outcome("unknown")},
	} {
		if result.Valid() {
			t.Fatalf("недопустимый результат признан допустимым: %+v", result)
		}
		if result.Retryable() {
			t.Fatalf("неизвестный исход признан повторяемым: %+v", result)
		}
		if result.Outcome == OutcomeSucceeded || result.Outcome == OutcomeNoWork {
			t.Fatalf("неизвестный исход превращён в успешный: %q", result.Outcome)
		}
	}
}

func TestCompatibleProcessDue(t *testing.T) {
	t.Parallel()

	err := transientError("ошибка")
	tests := []struct {
		name       string
		result     PassResult
		wantPurged int
		wantErr    error
	}{
		{"нет работы", PassResult{Outcome: OutcomeNoWork}, 0, nil},
		{"пропуск блокировки", PassResult{Outcome: OutcomeSkippedPurgeLock}, 0, nil},
		{"успех", PassResult{Outcome: OutcomeSucceeded, Purged: 2}, 2, nil},
		{"частичный успех", PassResult{Outcome: OutcomePartial, Purged: 1, Err: err}, 1, err},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			purged, gotErr := compatibleProcessDue(test.result)
			if purged != test.wantPurged {
				t.Fatalf("purged = %d, ожидалось %d", purged, test.wantPurged)
			}
			if !errors.Is(gotErr, test.wantErr) && gotErr != test.wantErr {
				t.Fatalf("err = %v, ожидалось %v", gotErr, test.wantErr)
			}
		})
	}
}

func TestCompatibleCheckDue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		result        dueResult
		err           error
		wantTransited bool
		wantErr       error
	}{
		{"переход", dueResult{Transitioned: true}, nil, true, nil},
		{"нет срока", dueResult{Skipped: true, Reason: "purge_lock_busy"}, nil, false, nil},
		{"ошибка перехода", dueResult{}, ErrNotOwner, false, ErrNotOwner},
		{"переход и ошибка cleanup", dueResult{Transitioned: true, CleanupFailed: true}, nil, true, ErrUnavailable},
		{"нет перехода и ошибка cleanup", dueResult{CleanupFailed: true}, nil, false, ErrUnavailable},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			transitioned, gotErr := compatibleCheckDue(test.result, test.err)
			if transitioned != test.wantTransited {
				t.Fatalf("transitioned = %t, ожидалось %t", transitioned, test.wantTransited)
			}
			if !errors.Is(gotErr, test.wantErr) && gotErr != test.wantErr {
				t.Fatalf("err = %v, ожидалось %v", gotErr, test.wantErr)
			}
		})
	}
}

func transientError(message string) error {
	return fmt.Errorf("%w: %s", ErrUnavailable, message)
}
