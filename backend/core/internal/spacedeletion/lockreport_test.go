package spacedeletion

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/export"
)

type fakeLocker struct {
	tryFn    func(key int64) (bool, error)
	unlockFn func(key int64) (bool, error)

	tryCalls    []int64
	unlockCalls []int64
	released    int
}

func (f *fakeLocker) tryLock(_ context.Context, key int64) (bool, error) {
	f.tryCalls = append(f.tryCalls, key)
	return f.tryFn(key)
}

func (f *fakeLocker) unlock(_ context.Context, key int64) (bool, error) {
	f.unlockCalls = append(f.unlockCalls, key)
	return f.unlockFn(key)
}

func (f *fakeLocker) release() {
	f.released++
}

func serviceWithLocker(locker passLocker, err error) *Service {
	return &Service{
		acquireLocker: func(context.Context) (passLocker, error) {
			if err != nil {
				return nil, err
			}
			return locker, nil
		},
	}
}

func TestLockPassFirstLockBusy(t *testing.T) {
	t.Parallel()

	locker := &fakeLocker{
		tryFn:    func(key int64) (bool, error) { return false, nil },
		unlockFn: func(int64) (bool, error) { return true, nil },
	}
	result := serviceWithLocker(locker, nil).lockPass(context.Background())

	if result.acquired {
		t.Fatal("проход признан приобретённым при занятом PurgeLockKey")
	}
	if result.outcome != OutcomeSkippedPurgeLock {
		t.Fatalf("outcome = %q, ожидался skipped_purge_lock", result.outcome)
	}
	if result.release != nil {
		t.Fatal("при занятом первом ключе создан release для отсутствующих блокировок")
	}
	if len(locker.unlockCalls) != 0 {
		t.Fatalf("unlock вызван при занятом первом ключе: %v", locker.unlockCalls)
	}
	if locker.released != 1 {
		t.Fatalf("соединение возвращено %d раз, ожидалось 1", locker.released)
	}
}

func TestLockPassSecondLockBusyReleasesFirst(t *testing.T) {
	t.Parallel()

	locker := &fakeLocker{
		tryFn: func(key int64) (bool, error) {
			return key == PurgeLockKey, nil
		},
		unlockFn: func(int64) (bool, error) { return true, nil },
	}
	result := serviceWithLocker(locker, nil).lockPass(context.Background())

	if result.acquired {
		t.Fatal("проход признан приобретённым при занятом ReconcileLockKey")
	}
	if result.outcome != OutcomeSkippedReconcileLock {
		t.Fatalf("outcome = %q, ожидался skipped_reconcile_lock", result.outcome)
	}
	if len(locker.unlockCalls) != 1 || locker.unlockCalls[0] != PurgeLockKey {
		t.Fatalf("освобождение = %v, ожидался только PurgeLockKey", locker.unlockCalls)
	}
	if !result.hasReport || !result.report.OK {
		t.Fatalf("отчёт об освобождении = %+v, ожидался OK", result.report)
	}
	if locker.released != 1 {
		t.Fatalf("соединение возвращено %d раз, ожидалось 1", locker.released)
	}
}

func TestLockPassFirstLockError(t *testing.T) {
	t.Parallel()

	cause := errors.New("acquire failed")
	locker := &fakeLocker{
		tryFn:    func(int64) (bool, error) { return false, cause },
		unlockFn: func(int64) (bool, error) { return true, nil },
	}
	result := serviceWithLocker(locker, nil).lockPass(context.Background())

	if result.err == nil || !errors.Is(result.err, ErrUnavailable) {
		t.Fatalf("err = %v, ожидалась ErrUnavailable", result.err)
	}
	if len(locker.unlockCalls) != 0 {
		t.Fatalf("unlock вызван после ошибки первого захвата: %v", locker.unlockCalls)
	}
	if locker.released != 1 {
		t.Fatalf("соединение возвращено %d раз, ожидалось 1", locker.released)
	}
}

func TestLockPassSecondLockError(t *testing.T) {
	t.Parallel()

	cause := errors.New("acquire failed")
	locker := &fakeLocker{
		tryFn: func(key int64) (bool, error) {
			if key == PurgeLockKey {
				return true, nil
			}
			return false, cause
		},
		unlockFn: func(int64) (bool, error) { return true, nil },
	}
	result := serviceWithLocker(locker, nil).lockPass(context.Background())

	if result.err == nil || !errors.Is(result.err, ErrUnavailable) {
		t.Fatalf("err = %v, ожидалась ErrUnavailable", result.err)
	}
	if len(locker.unlockCalls) != 1 || locker.unlockCalls[0] != PurgeLockKey {
		t.Fatalf("освобождение = %v, ожидался PurgeLockKey", locker.unlockCalls)
	}
	if !result.hasReport || !result.report.OK {
		t.Fatalf("отчёт об освобождении = %+v, ожидался OK", result.report)
	}
	if locker.released != 1 {
		t.Fatalf("соединение возвращено %d раз, ожидалось 1", locker.released)
	}
}

func TestLockPassReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	locker := &fakeLocker{
		tryFn:    func(int64) (bool, error) { return true, nil },
		unlockFn: func(int64) (bool, error) { return true, nil },
	}
	result := serviceWithLocker(locker, nil).lockPass(context.Background())
	if !result.acquired {
		t.Fatal("проход не приобрел блокировки")
	}

	first := result.release()
	second := result.release()

	if !first.OK || !second.OK {
		t.Fatalf("отчёты = %+v / %+v, ожидался OK", first, second)
	}
	want := []int64{export.ReconcileLockKey, PurgeLockKey}
	if len(locker.unlockCalls) != len(want) {
		t.Fatalf("unlock вызван %d раз, ожидалось %d: %v",
			len(locker.unlockCalls), len(want), locker.unlockCalls)
	}
	for index, key := range want {
		if locker.unlockCalls[index] != key {
			t.Fatalf("порядок освобождения = %v, ожидался %v", locker.unlockCalls, want)
		}
	}
	if locker.released != 1 {
		t.Fatalf("соединение возвращено %d раз, ожидалось 1", locker.released)
	}
}

func TestLockPassReleaseIsIdempotentAfterError(t *testing.T) {
	t.Parallel()

	locker := &fakeLocker{
		tryFn: func(int64) (bool, error) { return true, nil },
		unlockFn: func(int64) (bool, error) {
			return false, errors.New("unlock failed")
		},
	}
	result := serviceWithLocker(locker, nil).lockPass(context.Background())
	if !result.acquired {
		t.Fatal("проход не приобрел блокировки")
	}

	first := result.release()
	second := result.release()

	if first.OK || second.OK {
		t.Fatalf("отчёты = %+v / %+v, ожидался неуспех", first, second)
	}
	if first.UnlockError == nil || second.UnlockError == nil {
		t.Fatalf("отчёты = %+v / %+v, ожидалась ошибка освобождения", first, second)
	}
	if len(locker.unlockCalls) != 2 {
		t.Fatalf("unlock вызван %d раз, ожидалось 2 (первый release): %v",
			len(locker.unlockCalls), locker.unlockCalls)
	}
	if locker.released != 1 {
		t.Fatalf("соединение возвращено %d раз, ожидалось 1", locker.released)
	}
}

func TestLockPassReleaseReportsFalseAndError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		unlockFn   func(key int64) (bool, error)
		wantFalse  bool
		wantErr    bool
		wantReason string
	}{
		{
			name: "unlock false",
			unlockFn: func(key int64) (bool, error) {
				return key != export.ReconcileLockKey, nil
			},
			wantFalse:  true,
			wantReason: "advisory_unlock_false",
		},
		{
			name: "unlock error",
			unlockFn: func(key int64) (bool, error) {
				if key == export.ReconcileLockKey {
					return false, errors.New("unlock failed")
				}
				return true, nil
			},
			wantErr:    true,
			wantReason: "advisory_unlock_failed",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			locker := &fakeLocker{
				tryFn:    func(int64) (bool, error) { return true, nil },
				unlockFn: test.unlockFn,
			}
			result := serviceWithLocker(locker, nil).lockPass(context.Background())
			report := result.release()

			if report.OK {
				t.Fatal("неуспешное освобождение признано OK")
			}
			if report.UnlockFalse != test.wantFalse {
				t.Fatalf("UnlockFalse = %t, ожидалось %t", report.UnlockFalse, test.wantFalse)
			}
			if (report.UnlockError != nil) != test.wantErr {
				t.Fatalf("UnlockError = %v, ожидалось наличие=%t", report.UnlockError, test.wantErr)
			}
			if report.FailedKey != export.ReconcileLockKey {
				t.Fatalf("FailedKey = %d, ожидался %d", report.FailedKey, export.ReconcileLockKey)
			}
			if got := cleanupReason(report); got != test.wantReason {
				t.Fatalf("cleanupReason = %q, ожидалось %q", got, test.wantReason)
			}
			// В разделе 1 исключение соединения ещё не реализовано.
			if report.Excluded {
				t.Fatal("Excluded = true до реализации раздела 2")
			}
		})
	}
}

func TestCleanupReasonCloseReport(t *testing.T) {
	t.Parallel()

	report := LockReport{Excluded: true, CloseError: errors.New("close failed")}
	if got := cleanupReason(report); got != "advisory_connection_close_failed" {
		t.Fatalf("cleanupReason = %q, ожидалось advisory_connection_close_failed", got)
	}
}

func TestLockCaptureReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{"отмена", markLockManagement(context.Canceled), "context_cancelled"},
		{"timeout захвата", markLockManagement(context.DeadlineExceeded), "advisory_acquire_unknown"},
		{"неизвестный захват", markLockManagement(errors.New("lost")), "advisory_acquire_unknown"},
		{"ошибка PostgreSQL при захвате", unavailable(markLockManagement(&pgconn.PgError{Code: "08006"})), "advisory_acquire_unknown"},
		{"ошибка PostgreSQL при получении соединения", unavailable(&pgconn.PgError{Code: "08006"}), "postgres_unavailable"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := lockCaptureReason(test.err); got != test.want {
				t.Fatalf("lockCaptureReason = %q, ожидалось %q", got, test.want)
			}
		})
	}
}
