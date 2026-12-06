package pgadvisory

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

// TestBudgetStartsWithFourSeconds фиксирует первоначальный бюджет и отсутствие
// побочного таймера: создание бюджета не обращается к часам.
func TestBudgetStartsWithFourSeconds(t *testing.T) {
	b := newCleanupBudget()
	if b.remaining != cleanupBudgetTimeout {
		t.Fatalf("remaining=%s, ожидалось %s", b.remaining, cleanupBudgetTimeout)
	}
	if cleanupBudgetTimeout != 4*time.Second {
		t.Fatalf("cleanupBudgetTimeout=%s, утверждено 4s", cleanupBudgetTimeout)
	}
}

// TestBudgetReserveExclusionIsConservative проверяет списание 1 секунды на
// каждое предварительное исключение независимо от фактической длительности
// Close. Резерв не возвращается.
func TestBudgetReserveExclusionIsConservative(t *testing.T) {
	t0 := time.Now()
	b := newCleanupBudget()

	ctx, cancel := b.reserveExclusion(fixedClock(t0))
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || !deadline.Equal(t0.Add(closeTimeout)) {
		t.Fatalf("первый резерв: deadline=%s ok=%v, ожидался %s", deadline, ok, t0.Add(closeTimeout))
	}
	if got, want := b.remaining, cleanupBudgetTimeout-closeTimeout; got != want {
		t.Fatalf("remaining=%s, ожидалось %s", got, want)
	}

	t1 := t0.Add(3 * time.Second)
	ctx2, cancel2 := b.reserveExclusion(fixedClock(t1))
	defer cancel2()
	deadline2, _ := ctx2.Deadline()
	if !deadline2.Equal(t1.Add(closeTimeout)) {
		t.Fatalf("второй резерв: deadline=%s, ожидался %s", deadline2, t1.Add(closeTimeout))
	}
	if got, want := b.remaining, cleanupBudgetTimeout-2*closeTimeout; got != want {
		t.Fatalf("remaining=%s, ожидалось %s", got, want)
	}
}

// TestBudgetZeroRemainingReturnsExpiredContext фиксирует защитную границу:
// при нулевом остатке новый положительный интервал не создаётся.
func TestBudgetZeroRemainingReturnsExpiredContext(t *testing.T) {
	b := cleanupBudget{remaining: 0}
	ctx, cancel := b.reserveExclusion(fixedClock(time.Now()))
	defer cancel()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("ctx.Err()=%v, ожидался DeadlineExceeded", ctx.Err())
	}
	if b.remaining != 0 {
		t.Fatalf("remaining=%s, ожидался ноль", b.remaining)
	}
}

// TestBudgetTerminalDeadlineUsesRemainingAfterLongOwnership доказывает, что
// дедлайн терминальной фазы отсчитывается от её начала.
func TestBudgetTerminalDeadlineUsesRemainingAfterLongOwnership(t *testing.T) {
	t0 := time.Now()
	b := newCleanupBudget()
	releaseStart := t0.Add(120 * time.Second)
	got := b.terminalDeadline(fixedClock(releaseStart))
	if want := releaseStart.Add(cleanupBudgetTimeout); !got.Equal(want) {
		t.Fatalf("terminalDeadline=%s, ожидался %s", got, want)
	}
}

// TestBudgetOperationContextIsCappedByTerminalDeadline проверяет минимум из
// лимита операции и общего терминального дедлайна.
func TestBudgetOperationContextIsCappedByTerminalDeadline(t *testing.T) {
	t0 := time.Now()
	terminal := t0.Add(500 * time.Millisecond)
	ctx, cancel := operationContext(fixedClock(t0), terminal, unlockTimeout)
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || !deadline.Equal(terminal) {
		t.Fatalf("deadline=%s ok=%v, ожидался терминальный %s", deadline, ok, terminal)
	}
}

// TestCleanAcquireImmediateRelease проверяет штатный путь без расходования
// бюджета.
func TestCleanAcquireImmediateRelease(t *testing.T) {
	t0 := time.Now()
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(t0))
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	conn.queryContexts = nil
	callsBefore := conn.queryCalls

	report := result.Guard.Release()
	if !report.OK || report.BudgetExhausted {
		t.Fatalf("Release=%+v", report)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{20, 10}) {
		t.Fatalf("unlockKeys=%v, ожидался обратный порядок", conn.unlockKeys)
	}
	if conn.releaseCalls != 1 || conn.hijackCalls != 0 {
		t.Fatalf("release=%d hijack=%d", conn.releaseCalls, conn.hijackCalls)
	}
	if conn.queryCalls-callsBefore != 2 {
		t.Fatalf("SQL после Acquire=%d, ожидалось два unlock", conn.queryCalls-callsBefore)
	}
	if got := result.Guard.inner.budget.remaining; got != cleanupBudgetTimeout {
		t.Fatalf("remaining=%s, бюджет израсходован при владении", got)
	}
}

// TestSlowConnectionAcquireDoesNotConsumeBudget моделирует медленное получение
// соединения переводом часов: бюджет не расходуется на ожидание.
func TestSlowConnectionAcquireDoesNotConsumeBudget(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{
		conns:     []*fakeDedicatedConn{conn},
		onAcquire: func() { clock.at = clock.at.Add(30 * time.Second) },
	}

	result := acquireWith(context.Background(), connector, []int64{10}, clock.now)
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	if got := result.Guard.inner.budget.remaining; got != cleanupBudgetTimeout {
		t.Fatalf("remaining=%s, ожидание соединения израсходовало бюджет", got)
	}
	conn.queryContexts = nil
	if report := result.Guard.Release(); !report.OK {
		t.Fatalf("Release=%+v", report)
	}
	for _, query := range conn.queryContexts {
		if query.sql != unlockLockSQL {
			continue
		}
		if want := clock.at.Add(unlockTimeout); !query.deadline.Equal(want) {
			t.Fatalf("unlock deadline=%s, ожидался %s от начала Release", query.deadline, want)
		}
	}
}

// TestPreExclusionDeductsReserveEvenWhenCloseIsFast проверяет, что быстрый
// Close не возвращает списанный резерв.
func TestPreExclusionDeductsReserveEvenWhenCloseIsFast(t *testing.T) {
	t0 := time.Now()
	var closeDeadline time.Time
	first := &fakeDedicatedConn{
		id:            "A",
		residualCount: 1,
		onClose:       func(ctx context.Context) { closeDeadline, _ = ctx.Deadline() },
	}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(t0))
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	if want := t0.Add(closeTimeout); !closeDeadline.Equal(want) {
		t.Fatalf("Close deadline=%s, ожидался выделенный резерв %s", closeDeadline, want)
	}
	if got, want := result.Guard.inner.budget.remaining, cleanupBudgetTimeout-closeTimeout; got != want {
		t.Fatalf("remaining=%s, ожидалось %s: резерв не списан", got, want)
	}
	result.Guard.Release()
}

// TestResidualCheckErrorDoesNotRetry проверяет M1: ошибка проверки остатков
// даёт AcquireFailed без повторной попытки.
func TestResidualCheckErrorDoesNotRetry(t *testing.T) {
	checkErr := errors.New("residual check failed")
	conn := &fakeDedicatedConn{id: "A", residualErr: checkErr}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, checkErr) {
		t.Fatalf("result=%+v", result)
	}
	if connector.acquireCalls != 1 || result.Attempts != 1 {
		t.Fatalf("acquires=%d attempts=%d, повтор запрещён", connector.acquireCalls, result.Attempts)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
}

// TestUnknownCaptureDoesNotRetry проверяет M1: неизвестный результат захвата
// даёт AcquireUnknown без повтора и без отдельного unlock известных ключей.
func TestUnknownCaptureDoesNotRetry(t *testing.T) {
	networkErr := errors.New("network lost")
	conn := &fakeDedicatedConn{id: "A", acquisitions: []fakeResult{{err: networkErr}}}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(time.Now()))
	if result.Outcome != AcquireUnknown || !errors.Is(result.Err, networkErr) {
		t.Fatalf("result=%+v", result)
	}
	if connector.acquireCalls != 1 || result.Attempts != 1 {
		t.Fatalf("acquires=%d attempts=%d, повтор запрещён", connector.acquireCalls, result.Attempts)
	}
	if len(conn.unlockKeys) != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("unlock=%v hijack=%d close=%d", conn.unlockKeys, conn.hijackCalls, conn.closeCalls)
	}
}

// TestCancellationAfterFirstResidualDoesNotRetry проверяет, что отменённый
// родитель не начинает новую попытку.
func TestCancellationAfterFirstResidualDoesNotRetry(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	first := &fakeDedicatedConn{
		id:            "A",
		residualCount: 1,
		onClose:       func(context.Context) { cancelParent() },
	}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(parent, connector, []int64{10}, fixedClock(time.Now()))
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("result=%+v, ожидалась отмена родителя", result)
	}
	if connector.acquireCalls != 1 || result.Attempts != 1 {
		t.Fatalf("acquires=%d attempts=%d, после отмены новая попытка запрещена", connector.acquireCalls, result.Attempts)
	}
	if second.hijackCalls != 0 || second.closeCalls != 0 {
		t.Fatalf("второе соединение использовано: hijack=%d close=%d", second.hijackCalls, second.closeCalls)
	}
}

// TestSecondAcquireErrorFailsWithoutThirdAttempt проверяет ошибку получения
// второго соединения: AcquireFailed, списан только первый резерв.
func TestSecondAcquireErrorFailsWithoutThirdAttempt(t *testing.T) {
	poolErr := errors.New("pool unavailable")
	first := &fakeDedicatedConn{id: "A", residualCount: 1}
	connector := &fakeConnector{
		conns: []*fakeDedicatedConn{first},
		errs:  []error{nil, poolErr},
	}

	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, poolErr) {
		t.Fatalf("result=%+v", result)
	}
	if result.Reason != ReasonPostgresUnavailable {
		t.Fatalf("Reason=%q, ожидался postgres_unavailable", result.Reason)
	}
	if connector.acquireCalls != 2 || result.Attempts != 2 {
		t.Fatalf("acquires=%d attempts=%d", connector.acquireCalls, result.Attempts)
	}
	if len(result.CloseReports) != 1 {
		t.Fatalf("CloseReports=%v, ожидалось одно исключение", result.CloseReports)
	}
}

// TestPartialCaptureWithoutPreExclusion проверяет успешное частичное
// освобождение при занятом втором ключе без предварительного исключения.
func TestPartialCaptureWithoutPreExclusion(t *testing.T) {
	conn := &fakeDedicatedConn{
		id:           "A",
		acquisitions: []fakeResult{{value: true}, {value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
	if result.Outcome != AcquireBusy || !result.Busy || result.Key != 20 {
		t.Fatalf("result=%+v", result)
	}
	if result.Release == nil || !result.Release.OK || result.Release.BudgetExhausted {
		t.Fatalf("Release=%+v", result.Release)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{10}) {
		t.Fatalf("unlockKeys=%v", conn.unlockKeys)
	}
	if conn.releaseCalls != 1 || conn.hijackCalls != 0 {
		t.Fatalf("release=%d hijack=%d", conn.releaseCalls, conn.hijackCalls)
	}
}

// TestPartialCaptureAfterPreExclusion проверяет, что частичное освобождение
// использует сохранённый остаток (3 секунды), а не новый бюджет.
func TestPartialCaptureAfterPreExclusion(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 1}
	second := &fakeDedicatedConn{
		id:           "B",
		acquisitions: []fakeResult{{value: true}, {value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
	if result.Outcome != AcquireBusy || !result.Busy {
		t.Fatalf("result=%+v", result)
	}
	if result.Release == nil || !result.Release.OK {
		t.Fatalf("Release=%+v", result.Release)
	}
	if !reflect.DeepEqual(second.unlockKeys, []int64{10}) {
		t.Fatalf("unlockKeys=%v", second.unlockKeys)
	}
	if second.releaseCalls != 1 || second.hijackCalls != 0 {
		t.Fatalf("release=%d hijack=%d", second.releaseCalls, second.hijackCalls)
	}
}

// TestPartialCleanupFailureIsFailedNotBusy проверяет, что ошибка cleanup не
// маскируется безопасным AcquireBusy.
func TestPartialCleanupFailureIsFailedNotBusy(t *testing.T) {
	conn := &fakeDedicatedConn{
		id:           "A",
		acquisitions: []fakeResult{{value: true}, {value: false}},
		unlocks:      []fakeResult{{value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !result.Busy {
		t.Fatalf("result=%+v, ожидался AcquireFailed с сохранённым Busy", result)
	}
	if result.Release == nil || result.Release.OK || !result.Release.Excluded {
		t.Fatalf("Release=%+v", result.Release)
	}
	if conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("release=%d hijack=%d close=%d", conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}
}

// TestPartialCleanupFailureAfterPreExclusionIsFailedNotBusy проверяет строку
// 11 матрицы §9.3.8.9: остаток на первой попытке не маскирует ошибку cleanup
// второй попытки под безопасный AcquireBusy.
func TestPartialCleanupFailureAfterPreExclusionIsFailedNotBusy(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 1}
	second := &fakeDedicatedConn{
		id:           "B",
		acquisitions: []fakeResult{{value: true}, {value: false}},
		unlocks:      []fakeResult{{value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !result.Busy {
		t.Fatalf("result=%+v, ожидался AcquireFailed с сохранённым Busy", result)
	}
	if result.Release == nil || result.Release.OK || !result.Release.UnlockFalse {
		t.Fatalf("Release=%+v", result.Release)
	}
	if !result.Release.Excluded || second.hijackCalls != 1 || second.closeCalls != 1 || second.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d report=%+v",
			second.hijackCalls, second.closeCalls, second.releaseCalls, result.Release)
	}
}

// TestPartialReleaseWithExhaustedBudgetSkipsUnlock проверяет защитную границу
// нулевого остатка для частичного освобождения.
func TestPartialReleaseWithExhaustedBudgetSkipsUnlock(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	report := releaseKeys(conn, []int64{10}, cleanupBudget{remaining: 0}, fixedClock(time.Now()))

	if report.OK || !report.BudgetExhausted || !report.Excluded {
		t.Fatalf("report=%+v", report)
	}
	if report.Reason != ReasonAdvisoryCleanupBudgetExhausted {
		t.Fatalf("Reason=%q", report.Reason)
	}
	if !errors.Is(report.Err(), ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, потерян sentinel", report.Err())
	}
	if conn.unlockCall != 0 {
		t.Fatalf("unlockCall=%d, SQL после исчерпания запрещён", conn.unlockCall)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
}

// TestCancellationDuringReleaseKeepsCleanupIndependent проверяет отмену
// родителя во время первого unlock: cleanup продолжается на своём контексте.
func TestCancellationDuringReleaseKeepsCleanupIndependent(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	conn := &fakeDedicatedConn{id: "A"}
	conn.onQuery = func(sql string, args []any) {
		if sql == unlockLockSQL && firstInt64(args) == 20 {
			cancelParent()
		}
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(parent, connector, []int64{10, 20}, fixedClock(time.Now()))
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	report := result.Guard.Release()
	if !report.OK {
		t.Fatalf("Release=%+v, отмена родителя не должна прерывать cleanup", report)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{20, 10}) {
		t.Fatalf("unlockKeys=%v", conn.unlockKeys)
	}
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d", conn.releaseCalls)
	}
}

// TestCloseAfterUnlockFalseStaysWithinTerminalDeadline проверяет, что после
// неуспешного unlock Close не получает новый полный бюджет.
func TestCloseAfterUnlockFalseStaysWithinTerminalDeadline(t *testing.T) {
	t0 := time.Now()
	conn := &fakeDedicatedConn{id: "A", unlocks: []fakeResult{{value: false}}}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(t0))
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	result.Guard.inner.budget.remaining = 500 * time.Millisecond

	var closeDeadline time.Time
	var hasDeadline bool
	conn.onClose = func(ctx context.Context) { closeDeadline, hasDeadline = ctx.Deadline() }

	report := result.Guard.Release()
	if report.OK || !report.UnlockFalse || report.BudgetExhausted {
		t.Fatalf("report=%+v", report)
	}
	if !hasDeadline {
		t.Fatal("Close выполнен без дедлайна")
	}
	if want := t0.Add(500 * time.Millisecond); !closeDeadline.Equal(want) {
		t.Fatalf("Close deadline=%s, ожидался терминальный %s без нового бюджета", closeDeadline, want)
	}
}

// TestTerminalDeadlineExpirySkipsNextUnlock проверяет исчерпание общего
// дедлайна между операциями: следующая SQL-команда не отправляется.
func TestTerminalDeadlineExpirySkipsNextUnlock(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	conn := &fakeDedicatedConn{id: "A"}
	conn.onQuery = func(sql string, args []any) {
		if sql == unlockLockSQL && firstInt64(args) == 20 {
			clock.at = t0.Add(600 * time.Millisecond)
		}
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10, 20}, clock.now)
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	result.Guard.inner.budget.remaining = 500 * time.Millisecond

	report := result.Guard.Release()
	if report.OK || !report.BudgetExhausted || !report.Excluded {
		t.Fatalf("report=%+v", report)
	}
	if report.Reason != ReasonAdvisoryCleanupBudgetExhausted {
		t.Fatalf("Reason=%q", report.Reason)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{20}) {
		t.Fatalf("unlockKeys=%v, после дедлайна SQL запрещён", conn.unlockKeys)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
}

// TestReleaseReportJoinsBudgetAndOtherCauses проверяет, что исчерпание не
// перезаписывает первичную причину и все sentinel доступны через errors.Is.
func TestReleaseReportJoinsBudgetAndOtherCauses(t *testing.T) {
	unlockErr := errors.New("unlock failed")
	closeErr := errors.New("close failed")
	report := ReleaseReport{
		UnlockError:     unlockErr,
		CloseError:      closeErr,
		BudgetExhausted: true,
		Reason:          ReasonAdvisoryUnlockFailed,
	}
	err := report.Err()
	if !errors.Is(err, ErrUnlockFailed) || !errors.Is(err, unlockErr) {
		t.Fatalf("Err()=%v, потеряна причина unlock", err)
	}
	if !errors.Is(err, ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, потерян ErrCleanupBudgetExhausted", err)
	}
	if !errors.Is(err, ErrCloseFailed) || !errors.Is(err, closeErr) {
		t.Fatalf("Err()=%v, потеряна причина Close", err)
	}
	if report.Reason != ReasonAdvisoryUnlockFailed {
		t.Fatalf("Reason=%q, первичная причина перезаписана", report.Reason)
	}
}

// TestConcurrentReleaseCreatesSingleTerminalReport проверяет, что конкурентные
// Release не создают несколько бюджетов и выполняют cleanup один раз.
func TestConcurrentReleaseCreatesSingleTerminalReport(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	guard := mustAcquire(t, connector, []int64{10, 20}).Guard

	const workers = 8
	reports := make([]ReleaseReport, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			reports[index] = guard.Release()
		}(i)
	}
	wg.Wait()

	for i, report := range reports {
		if !report.OK {
			t.Fatalf("Release[%d]=%+v", i, report)
		}
	}
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d, ожидался один терминальный Release", conn.releaseCalls)
	}
	if len(conn.unlockKeys) != 2 {
		t.Fatalf("unlockKeys=%v, ожидалось два unlock", conn.unlockKeys)
	}
}

// TestRepeatedReleaseKeepsOriginalBudgetAndReport проверяет идемпотентность.
func TestRepeatedReleaseKeepsOriginalBudgetAndReport(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	guard := mustAcquire(t, connector, []int64{10}).Guard

	first := guard.Release()
	if !first.OK {
		t.Fatalf("first=%+v", first)
	}
	calls := conn.queryCalls
	second := guard.Release()
	if !second.OK {
		t.Fatalf("second=%+v", second)
	}
	if conn.queryCalls != calls {
		t.Fatalf("повторный Release отправил SQL: было %d, стало %d", calls, conn.queryCalls)
	}
	if got := guard.inner.budget.remaining; got != cleanupBudgetTimeout {
		t.Fatalf("remaining=%s, повторный Release создал бюджет", got)
	}
}

// TestReleaseAfterExcludeKeepsBudgetAndSendsNoSQL проверяет путь исключения.
func TestReleaseAfterExcludeKeepsBudgetAndSendsNoSQL(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	guard := mustAcquire(t, connector, []int64{10}).Guard

	if report := guard.inner.exclude(); report.Err != nil {
		t.Fatalf("exclude=%+v", report)
	}
	calls := conn.queryCalls

	report := guard.Release()
	if report.OK || !report.Excluded || report.BudgetExhausted {
		t.Fatalf("Release=%+v", report)
	}
	if conn.queryCalls != calls {
		t.Fatalf("Release после исключения отправил SQL: было %d, стало %d", calls, conn.queryCalls)
	}
	if got, want := guard.inner.budget.remaining, cleanupBudgetTimeout-closeTimeout; got != want {
		t.Fatalf("remaining=%s, ожидалось %s после исключения", got, want)
	}
}

// TestReleaseUnlockErrorMarksTerminalDeadlineExhaustion покрывает R1-T1–R1-T3:
// ошибка unlock до дедлайна не является исчерпанием, а на дедлайне и после него
// BudgetExhausted и sentinel обязательны при сохранении первичной причины.
func TestReleaseUnlockErrorMarksTerminalDeadlineExhaustion(t *testing.T) {
	t0 := time.Now()
	tests := []struct {
		name          string
		advance       time.Duration
		wantExhausted bool
	}{
		{"ошибка до дедлайна", 400 * time.Millisecond, false},
		{"ошибка ровно на дедлайне", 500 * time.Millisecond, true},
		{"ошибка после дедлайна", 600 * time.Millisecond, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			unlockErr := errors.New("injected unlock failure")
			clock := &testClock{at: t0}
			conn := &fakeDedicatedConn{
				id:      "A",
				unlocks: []fakeResult{{err: unlockErr}},
			}
			conn.onQuery = func(sql string, args []any) {
				if sql == unlockLockSQL && firstInt64(args) == 20 {
					clock.at = t0.Add(test.advance)
				}
			}
			var closeDeadline time.Time
			conn.onClose = func(ctx context.Context) {
				closeDeadline, _ = ctx.Deadline()
			}
			connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
			result := acquireWith(context.Background(), connector, []int64{10, 20}, clock.now)
			if result.Outcome != AcquireAcquired || result.Guard == nil {
				t.Fatalf("result=%+v", result)
			}
			result.Guard.inner.budget.remaining = 500 * time.Millisecond

			report := result.Guard.Release()
			if report.OK || !report.Excluded || !report.HasFailedKey || report.FailedKey != 20 {
				t.Fatalf("report=%+v", report)
			}
			if report.Reason != ReasonAdvisoryUnlockFailed {
				t.Fatalf("Reason=%q, первичная причина unlock потеряна", report.Reason)
			}
			if !errors.Is(report.UnlockError, unlockErr) {
				t.Fatalf("UnlockError=%v, потеряна исходная ошибка", report.UnlockError)
			}
			if report.BudgetExhausted != test.wantExhausted {
				t.Fatalf("BudgetExhausted=%v, ожидалось %v", report.BudgetExhausted, test.wantExhausted)
			}
			if got := errors.Is(report.Err(), ErrCleanupBudgetExhausted); got != test.wantExhausted {
				t.Fatalf("errors.Is(ErrCleanupBudgetExhausted)=%v, ожидалось %v; Err()=%v", got, test.wantExhausted, report.Err())
			}
			if !errors.Is(report.Err(), ErrUnlockFailed) {
				t.Fatalf("Err()=%v, потеряна причина unlock", report.Err())
			}
			if !reflect.DeepEqual(conn.unlockKeys, []int64{20}) {
				t.Fatalf("unlockKeys=%v, после ошибки дальнейшие unlock запрещены", conn.unlockKeys)
			}
			if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
				t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
			}
			if want := t0.Add(500 * time.Millisecond); !closeDeadline.Equal(want) {
				t.Fatalf("Close deadline=%s, ожидался терминальный %s без нового бюджета", closeDeadline, want)
			}
		})
	}
}

// TestReleaseOrdinaryUnlockTimeoutIsNotBudgetExhaustion покрывает R1-T4:
// таймаут отдельного unlock при положительном остатке общего бюджета не даёт
// BudgetExhausted и sentinel исчерпания.
func TestReleaseOrdinaryUnlockTimeoutIsNotBudgetExhaustion(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	conn := &fakeDedicatedConn{
		id:      "A",
		unlocks: []fakeResult{{err: context.DeadlineExceeded}},
	}
	conn.onQuery = func(sql string, args []any) {
		if sql == unlockLockSQL && firstInt64(args) == 20 {
			clock.at = t0.Add(unlockTimeout)
		}
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10, 20}, clock.now)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("result=%+v", result)
	}

	report := result.Guard.Release()
	if report.OK || !report.Excluded || report.UnlockFalse {
		t.Fatalf("report=%+v", report)
	}
	if !errors.Is(report.UnlockError, context.DeadlineExceeded) {
		t.Fatalf("UnlockError=%v, ожидался таймаут отдельного unlock", report.UnlockError)
	}
	if report.Reason != ReasonAdvisoryUnlockFailed {
		t.Fatalf("Reason=%q", report.Reason)
	}
	if report.BudgetExhausted {
		t.Fatalf("report=%+v, обычный timeout не должен считаться исчерпанием", report)
	}
	if errors.Is(report.Err(), ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, ложный sentinel исчерпания", report.Err())
	}
}

// TestReleaseUnlockFalseAtTerminalDeadlineKeepsPrimaryReason покрывает R1-T5:
// при false unlock и истёкшем дедлайне первичной остаётся причина false, а
// исчерпание добавляется отдельным фактом.
func TestReleaseUnlockFalseAtTerminalDeadlineKeepsPrimaryReason(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	conn := &fakeDedicatedConn{
		id:      "A",
		unlocks: []fakeResult{{value: false}},
	}
	conn.onQuery = func(sql string, args []any) {
		if sql == unlockLockSQL && firstInt64(args) == 20 {
			clock.at = t0.Add(500 * time.Millisecond)
		}
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10, 20}, clock.now)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("result=%+v", result)
	}
	result.Guard.inner.budget.remaining = 500 * time.Millisecond

	report := result.Guard.Release()
	if report.OK || !report.UnlockFalse || !report.BudgetExhausted || !report.Excluded {
		t.Fatalf("report=%+v", report)
	}
	if report.Reason != ReasonAdvisoryUnlockFalse {
		t.Fatalf("Reason=%q, первичная причина false перезаписана", report.Reason)
	}
	if errors.Is(report.Err(), ErrUnlockFailed) {
		t.Fatalf("Err()=%v, ложная причина unlock error", report.Err())
	}
	if !errors.Is(report.Err(), ErrUnlockFalse) || !errors.Is(report.Err(), ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, потеряна одна из причин", report.Err())
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{20}) {
		t.Fatalf("unlockKeys=%v", conn.unlockKeys)
	}
}

// TestReleaseUnlockErrorThenClosePastDeadlineKeepsAllCauses покрывает R1-T7,
// R1-T8 и R1-T10: дедлайн истекает во время Close, сохраняются первичная
// ошибка unlock, факт исчерпания, ошибка Close и идентичный повторный отчёт.
func TestReleaseUnlockErrorThenClosePastDeadlineKeepsAllCauses(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	unlockErr := errors.New("unlock failed")
	closeErr := errors.New("close failed")
	conn := &fakeDedicatedConn{
		id:       "A",
		unlocks:  []fakeResult{{err: unlockErr}},
		closeErr: closeErr,
	}
	conn.onClose = func(context.Context) {
		clock.at = t0.Add(600 * time.Millisecond)
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10}, clock.now)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("result=%+v", result)
	}
	result.Guard.inner.budget.remaining = 500 * time.Millisecond

	report := result.Guard.Release()
	if report.OK || !report.Excluded || !report.BudgetExhausted {
		t.Fatalf("report=%+v", report)
	}
	if report.Reason != ReasonAdvisoryUnlockFailed ||
		report.CloseReason != ReasonAdvisoryConnectionCloseFailed {
		t.Fatalf("Reason=%q CloseReason=%q, причины перезаписаны", report.Reason, report.CloseReason)
	}
	if !errors.Is(report.UnlockError, unlockErr) || !errors.Is(report.CloseError, closeErr) {
		t.Fatalf("UnlockError=%v CloseError=%v, потеряны исходные ошибки", report.UnlockError, report.CloseError)
	}
	if !errors.Is(report.Err(), ErrUnlockFailed) ||
		!errors.Is(report.Err(), ErrCleanupBudgetExhausted) ||
		!errors.Is(report.Err(), ErrCloseFailed) {
		t.Fatalf("Err()=%v, потеряна одна из причин", report.Err())
	}
	if !errors.Is(report.Err(), unlockErr) || !errors.Is(report.Err(), closeErr) {
		t.Fatalf("Err()=%v, потеряны исходные ошибки", report.Err())
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{10}) {
		t.Fatalf("unlockKeys=%v", conn.unlockKeys)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}

	calls := conn.queryCalls
	second := result.Guard.Release()
	if !reflect.DeepEqual(second, report) {
		t.Fatalf("второй Release=%+v, ожидался идентичный %+v", second, report)
	}
	if conn.queryCalls != calls || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("повторный Release выполнил cleanup: query=%d hijack=%d close=%d", conn.queryCalls, conn.hijackCalls, conn.closeCalls)
	}
}

// TestPartialReleaseUnlockErrorAtDeadlineReportsExhaustion покрывает R1-T9:
// частичное освобождение не теряет BudgetExhausted в AcquireResult.
func TestPartialReleaseUnlockErrorAtDeadlineReportsExhaustion(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	unlockErr := errors.New("unlock failed")
	conn := &fakeDedicatedConn{
		id:           "A",
		acquisitions: []fakeResult{{value: true}, {value: false}},
		unlocks:      []fakeResult{{err: unlockErr}},
	}
	conn.onQuery = func(sql string, args []any) {
		if sql == unlockLockSQL && firstInt64(args) == 10 {
			clock.at = t0.Add(500 * time.Millisecond)
		}
	}
	var closeDeadline time.Time
	conn.onClose = func(ctx context.Context) {
		closeDeadline, _ = ctx.Deadline()
	}
	budget := cleanupBudget{remaining: 500 * time.Millisecond}

	result := captureAcquired(context.Background(), conn, []int64{10, 20}, &budget, clock.now, AcquireResult{})
	if result.Outcome != AcquireFailed || !result.Busy || !result.BudgetExhausted {
		t.Fatalf("result=%+v", result)
	}
	if result.Release == nil || result.Release.OK || !result.Release.BudgetExhausted {
		t.Fatalf("Release=%+v, BudgetExhausted потерян", result.Release)
	}
	if result.Release.Reason != ReasonAdvisoryUnlockFailed {
		t.Fatalf("Reason=%q", result.Release.Reason)
	}
	if !errors.Is(result.Err, ErrUnlockFailed) || !errors.Is(result.Err, ErrCleanupBudgetExhausted) {
		t.Fatalf("Err=%v, потеряна одна из причин", result.Err)
	}
	if len(result.CloseReports) != 1 ||
		!errors.Is(result.CloseReports[0].Err, result.Release.CloseError) ||
		result.CloseReports[0].Reason != result.Release.CloseReason {
		t.Fatalf("CloseReports=%+v Release=%+v, причина Close не зеркалирована", result.CloseReports, result.Release)
	}
	if want := t0.Add(500 * time.Millisecond); !closeDeadline.Equal(want) {
		t.Fatalf("Close deadline=%s, ожидался терминальный %s", closeDeadline, want)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{10}) {
		t.Fatalf("unlockKeys=%v", conn.unlockKeys)
	}
	if conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("release=%d hijack=%d close=%d", conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}
}

// TestConcurrentReleaseOnExhaustedBudgetKeepsSingleTerminalReport покрывает
// R1-T11: конкурентные Release при исчерпанном бюджете выполняют один cleanup
// и возвращают один терминальный отчёт.
func TestConcurrentReleaseOnExhaustedBudgetKeepsSingleTerminalReport(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	guard := mustAcquire(t, connector, []int64{10, 20}).Guard
	guard.inner.budget.remaining = 0

	const workers = 8
	reports := make([]ReleaseReport, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			reports[index] = guard.Release()
		}(i)
	}
	wg.Wait()

	if reports[0].OK || !reports[0].BudgetExhausted || !reports[0].Excluded {
		t.Fatalf("Release[0]=%+v", reports[0])
	}
	for i := 1; i < workers; i++ {
		if !reflect.DeepEqual(reports[i], reports[0]) {
			t.Fatalf("Release[%d]=%+v, ожидался %+v", i, reports[i], reports[0])
		}
	}
	if len(conn.unlockKeys) != 0 {
		t.Fatalf("unlockKeys=%v, SQL после исчерпания запрещён", conn.unlockKeys)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
}
