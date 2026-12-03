package pgadvisory

import (
	"context"
	"errors"
	"testing"
	"time"
)

// exclusionGuard создаёт Guard, который действительно владеет соединением.
// Путь exclude проверяется отдельно от захвата, поэтому счётчики Hijack,
// Close и Release относятся только к исключению.
func exclusionGuard(t *testing.T, conn *fakeDedicatedConn, now func() time.Time) *Guard {
	t.Helper()
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{41, 42}, now)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("подготовка Guard: outcome=%v err=%v", result.Outcome, result.Err)
	}
	return result.Guard
}

func assertExclusionCounts(t *testing.T, conn *fakeDedicatedConn, hijack, close, release int) {
	t.Helper()
	if conn.hijackCalls != hijack || conn.closeCalls != close || conn.releaseCalls != release {
		t.Fatalf("hijack=%d close=%d release=%d, ожидалось %d/%d/%d",
			conn.hijackCalls, conn.closeCalls, conn.releaseCalls, hijack, close, release)
	}
}

// TestExclusionLifecycleMatrix фиксирует обязательную матрицу задачи 2.5:
// Hijack выполняется ровно один раз, Close не повторяется, соединение не
// возвращается в пул.
func TestExclusionLifecycleMatrix(t *testing.T) {
	closeErr := errors.New("injected close failure")

	t.Run("штатное исключение", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A"}
		guard := exclusionGuard(t, conn, fixedClock(time.Now()))

		report := guard.inner.exclude()
		if report.Err != nil || report.Reason != "" {
			t.Fatalf("report=%+v, ожидался успешный Close без причины", report)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)

		stored := guard.Release()
		if stored.OK || !stored.Excluded || stored.CloseError != nil || stored.CloseReason != "" {
			t.Fatalf("Release после исключения = %+v", stored)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("Close вернул ошибку", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", closeErr: closeErr}
		guard := exclusionGuard(t, conn, fixedClock(time.Now()))

		report := guard.inner.exclude()
		if !errors.Is(report.Err, closeErr) || report.Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("report=%+v, ожидалась безопасная категория отказа Close", report)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)

		stored := guard.Release()
		if !errors.Is(stored.CloseError, closeErr) || stored.CloseReason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("Release после исключения = %+v, обе причины должны сохраняться", stored)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("общий бюджет истёк, Close ждёт дедлайн", func(t *testing.T) {
		// t0 заведомо в прошлом и для fake-часов, и для реального
		// context.WithDeadline: общий бюджет уже истёк, новый не создаётся.
		t0 := time.Now().Add(-5 * time.Second)
		clock := &testClock{at: t0}
		conn := &fakeDedicatedConn{id: "A"}
		guard := exclusionGuard(t, conn, clock.now)

		clock.at = t0.Add(cleanupBudgetTimeout + time.Second)
		var (
			closeDeadline time.Time
			hasDeadline   bool
			closeCtxErr   error
		)
		conn.onClose = func(ctx context.Context) {
			closeDeadline, hasDeadline = ctx.Deadline()
			// Управляемая блокировка: операция ждёт завершения контекста, а
			// независимый ограничитель не даёт тесту зависнуть при дефекте.
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			closeCtxErr = ctx.Err()
		}

		started := time.Now()
		report := guard.inner.exclude()
		if elapsed := time.Since(started); elapsed > 2*time.Second {
			t.Fatalf("Close ждал %s, ожидался истёкший дедлайн", elapsed)
		}
		if !hasDeadline || !closeDeadline.Equal(t0.Add(cleanupBudgetTimeout)) {
			t.Fatalf("Close получил дедлайн %s (%v), ожидался исходный общий %s",
				closeDeadline, hasDeadline, t0.Add(cleanupBudgetTimeout))
		}
		if !errors.Is(closeCtxErr, context.DeadlineExceeded) {
			t.Fatalf("Close context err=%v, ожидался истёкший бюджет", closeCtxErr)
		}
		if !errors.Is(report.Err, context.DeadlineExceeded) || report.Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("report=%+v, ожидалась ошибка Close с безопасной категорией", report)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("родительский контекст отменён", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		conn := &fakeDedicatedConn{id: "A"}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(parent, connector, []int64{41}, fixedClock(time.Now()))
		if result.Outcome != AcquireAcquired || result.Guard == nil {
			t.Fatalf("result=%+v", result)
		}
		cancelParent()

		var closeCtxErr error
		var closeCtxDone bool
		conn.onClose = func(ctx context.Context) {
			closeCtxErr = ctx.Err()
			closeCtxDone = ctx.Done() != nil
		}
		report := result.Guard.inner.exclude()
		if closeCtxErr != nil || !closeCtxDone {
			t.Fatalf("Close получил отменённый контекст: err=%v done=%v", closeCtxErr, closeCtxDone)
		}
		if report.Err != nil {
			t.Fatalf("report=%+v", report)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("повторное исключение", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", closeErr: closeErr}
		guard := exclusionGuard(t, conn, fixedClock(time.Now()))

		first := guard.inner.exclude()
		second := guard.inner.exclude()
		if !errors.Is(second.Err, closeErr) || second.Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("повторный exclude = %+v, ожидался сохранённый терминальный отчёт", second)
		}
		if first.Err != second.Err {
			t.Fatalf("повторный exclude вернул другую ошибку: %v / %v", first.Err, second.Err)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("Release после исключения", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A"}
		guard := exclusionGuard(t, conn, fixedClock(time.Now()))

		guard.inner.exclude()
		report := guard.Release()
		if report.OK || !report.Excluded || report.UnlockError != nil {
			t.Fatalf("Release после исключения = %+v", report)
		}
		if len(conn.unlockKeys) != 0 {
			t.Fatalf("после исключения отправлены unlock: %v", conn.unlockKeys)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})
}

// TestCloseFailureCategoryOnAllExclusionPaths проверяет, что безопасная
// категория отказа Close доступна будущему адаптеру на каждом пути, где
// соединение исключается, а не только в Guard.Release.
func TestCloseFailureCategoryOnAllExclusionPaths(t *testing.T) {
	closeErr := errors.New("close failed")

	t.Run("ошибка проверки остатка", func(t *testing.T) {
		conn := &fakeDedicatedConn{
			id:          "A",
			residualErr: errors.New("residual check failed"),
			closeErr:    closeErr,
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

		result := acquireWith(context.Background(), connector, []int64{41}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || len(result.CloseReports) != 1 {
			t.Fatalf("result=%+v", result)
		}
		if !errors.Is(result.CloseReports[0].Err, closeErr) ||
			result.CloseReports[0].Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("CloseReport=%+v, ожидалась безопасная категория", result.CloseReports[0])
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("остаток на двух попытках", func(t *testing.T) {
		first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: closeErr}
		second := &fakeDedicatedConn{id: "B", residualCount: 1, closeErr: closeErr}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

		result := acquireWith(context.Background(), connector, []int64{41}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || len(result.CloseReports) != 2 {
			t.Fatalf("result=%+v", result)
		}
		for i, report := range result.CloseReports {
			if !errors.Is(report.Err, closeErr) || report.Reason != ReasonAdvisoryConnectionCloseFailed {
				t.Fatalf("CloseReport[%d]=%+v", i, report)
			}
		}
		assertExclusionCounts(t, first, 1, 1, 0)
		assertExclusionCounts(t, second, 1, 1, 0)
	})

	t.Run("отмена между захватами", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		conn := &fakeDedicatedConn{id: "A", closeErr: closeErr}
		conn.onQuery = func(sql string, args []any) {
			if sql == acquireLockSQL && firstInt64(args) == 41 {
				cancelParent()
			}
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

		result := acquireWith(parent, connector, []int64{41, 42}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || len(result.CloseReports) != 1 {
			t.Fatalf("result=%+v", result)
		}
		if result.CloseReports[0].Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("CloseReport=%+v", result.CloseReports[0])
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("неизвестный результат захвата", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", closeErr: closeErr}
		conn.handler = func(sql string, _ []any) (fakeRow, bool) {
			if sql == acquireLockSQL {
				return fakeRow{err: errors.New("acquire failed")}, true
			}
			return fakeRow{}, false
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

		result := acquireWith(context.Background(), connector, []int64{41}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || result.Reason != ReasonAdvisoryAcquireUnknown {
			t.Fatalf("result=%+v", result)
		}
		if len(result.CloseReports) != 1 || result.CloseReports[0].Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("CloseReports=%+v", result.CloseReports)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("ошибка освобождения при частичном захвате", func(t *testing.T) {
		conn := &fakeDedicatedConn{
			id:           "A",
			acquisitions: []fakeResult{{value: true}, {value: false}},
			unlocks:      []fakeResult{{value: false}},
			closeErr:     closeErr,
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

		result := acquireWith(context.Background(), connector, []int64{41, 42}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || result.Release == nil {
			t.Fatalf("result=%+v", result)
		}
		if result.Release.Reason != ReasonAdvisoryUnlockFalse ||
			result.Release.CloseReason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("Release=%+v, обе причины должны сохраняться раздельно", result.Release)
		}
		if len(result.CloseReports) != 1 ||
			result.CloseReports[0].Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("CloseReports=%+v", result.CloseReports)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})
}

// TestReleaseReportKeepsUnlockAndCloseCategoriesSeparately фиксирует L3:
// одновременные причины unlock и Close сохраняются обе, без самостоятельного
// выбора глобального приоритета.
func TestReleaseReportKeepsUnlockAndCloseCategoriesSeparately(t *testing.T) {
	closeErr := errors.New("close failed")

	t.Run("unlock false и ошибка Close", func(t *testing.T) {
		conn := &fakeDedicatedConn{
			id:       "A",
			unlocks:  []fakeResult{{value: false}},
			closeErr: closeErr,
		}
		guard := mustAcquire(t, &fakeConnector{conns: []*fakeDedicatedConn{conn}}, []int64{10}).Guard

		report := guard.Release()
		if report.OK || !report.UnlockFalse || !report.Excluded {
			t.Fatalf("Release = %+v", report)
		}
		if report.Reason != ReasonAdvisoryUnlockFalse {
			t.Fatalf("Reason=%q, ожидалась причина unlock", report.Reason)
		}
		if report.CloseReason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("CloseReason=%q, ожидалась причина Close", report.CloseReason)
		}
		if !errors.Is(report.CloseError, closeErr) || report.UnlockError != nil {
			t.Fatalf("ошибки перепутаны: UnlockError=%v CloseError=%v", report.UnlockError, report.CloseError)
		}
		combined := report.Err()
		if !errors.Is(combined, ErrUnlockFalse) || !errors.Is(combined, ErrCloseFailed) {
			t.Fatalf("Err()=%v, ожидались обе типизированные причины", combined)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
		queries := conn.queryCalls

		// Терминальное состояние: повторный exclude возвращает сохранённую
		// ошибку Close и его категорию, не выполняя Hijack/Close/SQL.
		repeated := guard.inner.exclude()
		if !errors.Is(repeated.Err, closeErr) ||
			repeated.Reason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("повторный exclude = %+v, ожидалась сохранённая ошибка Close", repeated)
		}

		// Повторный Release сохраняет исходный терминальный отчёт, а не
		// выполняет освобождение заново.
		again := guard.Release()
		if again.OK || !again.UnlockFalse || !again.Excluded ||
			again.Reason != ReasonAdvisoryUnlockFalse ||
			again.CloseReason != ReasonAdvisoryConnectionCloseFailed ||
			!errors.Is(again.CloseError, closeErr) || again.UnlockError != nil {
			t.Fatalf("повторный Release = %+v, терминальный отчёт потерян", again)
		}
		if conn.queryCalls != queries {
			t.Fatalf("повторные exclude/Release отправили SQL: было %d, стало %d", queries, conn.queryCalls)
		}
		assertExclusionCounts(t, conn, 1, 1, 0)
	})

	t.Run("ошибка unlock и ошибка Close", func(t *testing.T) {
		unlockErr := errors.New("unlock failed")
		conn := &fakeDedicatedConn{
			id:       "A",
			unlocks:  []fakeResult{{err: unlockErr}},
			closeErr: closeErr,
		}
		guard := mustAcquire(t, &fakeConnector{conns: []*fakeDedicatedConn{conn}}, []int64{10}).Guard

		report := guard.Release()
		if report.Reason != ReasonAdvisoryUnlockFailed ||
			report.CloseReason != ReasonAdvisoryConnectionCloseFailed {
			t.Fatalf("Release = %+v", report)
		}
		if !errors.Is(report.UnlockError, unlockErr) || !errors.Is(report.CloseError, closeErr) {
			t.Fatalf("ошибки не сохранены: UnlockError=%v CloseError=%v", report.UnlockError, report.CloseError)
		}
		combined := report.Err()
		if !errors.Is(combined, ErrUnlockFailed) || !errors.Is(combined, ErrCloseFailed) {
			t.Fatalf("Err()=%v, ожидались обе типизированные причины", combined)
		}
	})
}
