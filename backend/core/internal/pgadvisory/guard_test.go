package pgadvisory

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// fakeRow — управляемый pgx.Row для проверки ошибок QueryRow/Scan.
type fakeRow struct {
	count int64
	err   error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return errors.New("неожиданное число аргументов Scan")
	}
	target, ok := dest[0].(*int64)
	if !ok {
		return errors.New("неожиданный тип аргумента Scan")
	}
	*target = r.count
	return nil
}

type fakeDedicatedConn struct {
	id string

	// residualCount — результат проверки pg_locks.
	residualCount int64
	queryErr      error
	scanErr       error
	onQuery       func()

	queryCalls   int
	releaseCalls int
	hijackCalls  int
	closeCalls   int

	closeErr error
	onClose  func(context.Context)

	lastSQL  string
	lastArgs []any
	order    *[]string
}

func (c *fakeDedicatedConn) queryRow(_ context.Context, sql string, args ...any) pgx.Row {
	c.queryCalls++
	c.record("query")
	c.lastSQL = sql
	c.lastArgs = args
	if c.onQuery != nil {
		c.onQuery()
	}
	err := c.queryErr
	if err == nil {
		err = c.scanErr
	}
	return fakeRow{count: c.residualCount, err: err}
}

func (c *fakeDedicatedConn) release() {
	c.releaseCalls++
	c.record("release")
}

func (c *fakeDedicatedConn) hijack() closeableConn {
	c.hijackCalls++
	c.record("hijack")
	return &fakeCloseableConn{owner: c}
}

func (c *fakeDedicatedConn) record(step string) {
	if c.order != nil {
		*c.order = append(*c.order, c.id+":"+step)
	}
}

type fakeCloseableConn struct {
	owner *fakeDedicatedConn
}

func (c *fakeCloseableConn) Close(ctx context.Context) error {
	c.owner.closeCalls++
	c.owner.record("close")
	if c.owner.onClose != nil {
		c.owner.onClose(ctx)
	}
	if c.owner.closeErr != nil {
		return c.owner.closeErr
	}
	// Если бюджет уже истёк, честно возвращаем ошибку контекста: ожидание
	// ограничено, а не бесконечно.
	return ctx.Err()
}

type fakeConnector struct {
	conns []*fakeDedicatedConn
	errs  []error

	acquireCalls int
	order        *[]string
}

func (f *fakeConnector) acquire(ctx context.Context) (dedicatedConn, error) {
	f.acquireCalls++
	if f.order != nil {
		*f.order = append(*f.order, "acquire")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	index := f.acquireCalls - 1
	if index < len(f.errs) && f.errs[index] != nil {
		return nil, f.errs[index]
	}
	if index < len(f.conns) {
		return f.conns[index], nil
	}
	return nil, errors.New("неожиданный Acquire")
}

func fixedClock(at time.Time) func() time.Time {
	return func() time.Time { return at }
}

func readyGuard(t *testing.T, connector *fakeConnector, keys []int64) *guard {
	t.Helper()
	result := prepareWith(context.Background(), connector, keys, fixedClock(time.Now()))
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("подготовка не завершилась clean: outcome=%v err=%v", result.outcome, result.err)
	}
	return result.guard
}

func TestPrepareRejectsInvalidKeySetBeforePool(t *testing.T) {
	tests := []struct {
		name string
		keys []int64
		want error
	}{
		{name: "пустой набор", keys: nil, want: ErrNoKeys},
		{name: "дубликат в начале", keys: []int64{7, 7, 9}, want: ErrDuplicateKey},
		{name: "дубликат в конце", keys: []int64{7, 9, 7}, want: ErrDuplicateKey},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			connector := &fakeConnector{conns: []*fakeDedicatedConn{{id: "A"}}}
			result := prepareWith(context.Background(), connector, test.keys, fixedClock(time.Now()))
			if !errors.Is(result.err, test.want) {
				t.Fatalf("err = %v, ожидался %v", result.err, test.want)
			}
			if result.outcome != prepareFailed || result.guard != nil {
				t.Fatalf("outcome=%v guard=%v, ожидался отказ без соединения", result.outcome, result.guard)
			}
			if connector.acquireCalls != 0 {
				t.Fatalf("Acquire вызван %d раз при недопустимом наборе", connector.acquireCalls)
			}
			if connector.conns[0].queryCalls != 0 {
				t.Fatalf("SQL выполнен %d раз при недопустимом наборе", connector.conns[0].queryCalls)
			}
			if connector.conns[0].hijackCalls != 0 || connector.conns[0].closeCalls != 0 ||
				connector.conns[0].releaseCalls != 0 {
				t.Fatalf("hijack=%d close=%d release=%d при недопустимом наборе",
					connector.conns[0].hijackCalls, connector.conns[0].closeCalls, connector.conns[0].releaseCalls)
			}
		})
	}
}

func TestPrepareFirstAcquireErrorLeavesNoConnection(t *testing.T) {
	acquireErr := errors.New("pool недоступен")
	connector := &fakeConnector{errs: []error{acquireErr}}
	result := prepareWith(context.Background(), connector, []int64{1}, fixedClock(time.Now()))
	if result.outcome != prepareFailed || !errors.Is(result.err, acquireErr) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ Acquire", result.outcome, result.err)
	}
	if result.guard != nil || result.attempts != 1 {
		t.Fatalf("guard=%v attempts=%d, ожидалось отсутствие соединения и одна попытка", result.guard, result.attempts)
	}
	if len(result.closeReports) != 0 {
		t.Fatalf("CloseReport = %v, ожидался пустой отчёт", result.closeReports)
	}
}

func TestPrepareCleanConnectionKeepsOrderAndDoesNotExclude(t *testing.T) {
	order := []string{}
	conn := &fakeDedicatedConn{id: "A", order: &order}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}, order: &order}
	keys := []int64{9, 1, -3, 1 << 40}

	result := prepareWith(context.Background(), connector, keys, fixedClock(time.Now()))
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось clean-соединение", result.outcome, result.err)
	}
	if result.attempts != 1 || len(result.closeReports) != 0 {
		t.Fatalf("attempts=%d reports=%v, ожидалась одна попытка без исключения", result.attempts, result.closeReports)
	}
	if conn.hijackCalls != 0 || conn.closeCalls != 0 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d, чистое соединение не должно исключаться или освобождаться",
			conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
	if !reflect.DeepEqual(result.guard.keys, keys) {
		t.Fatalf("keys = %v, ожидался исходный порядок %v", result.guard.keys, keys)
	}
	if conn.queryCalls != 1 {
		t.Fatalf("SQL проверки выполнен %d раз, ожидался один", conn.queryCalls)
	}
	if conn.lastSQL != residualLocksSQL {
		t.Fatal("проверка остатка выполнена неутверждённым SQL")
	}
	args, ok := conn.lastArgs[0].([]int64)
	if !ok {
		t.Fatalf("параметр проверки = %T, ожидался []int64", conn.lastArgs[0])
	}
	if !reflect.DeepEqual(args, keys) {
		t.Fatalf("параметр проверки = %v, ожидался исходный порядок %v", args, keys)
	}
	if !reflect.DeepEqual(order, []string{"acquire", "A:query"}) {
		t.Fatalf("порядок операций = %v", order)
	}
}

func TestPrepareFirstResidualExcludesExactlyOnce(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 1}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := prepareWith(context.Background(), connector, []int64{42}, fixedClock(time.Now()))
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое второе соединение", result.outcome, result.err)
	}
	if result.attempts != 2 {
		t.Fatalf("attempts=%d, ожидалось ровно две попытки", result.attempts)
	}
	if first.hijackCalls != 1 || first.closeCalls != 1 {
		t.Fatalf("первое соединение: hijack=%d close=%d, ожидалось по одному", first.hijackCalls, first.closeCalls)
	}
	if first.releaseCalls != 0 {
		t.Fatalf("небезопасное соединение возвращено в пул %d раз", first.releaseCalls)
	}
	if second.hijackCalls != 0 || second.closeCalls != 0 || second.releaseCalls != 0 {
		t.Fatalf("чистое второе соединение: hijack=%d close=%d release=%d", second.hijackCalls, second.closeCalls, second.releaseCalls)
	}
	if len(result.closeReports) != 1 || result.closeReports[0].Err != nil {
		t.Fatalf("CloseReport = %v, ожидался один успешный отчёт", result.closeReports)
	}
}

func TestPrepareResidualOnBothAttemptsIsStatusUnknown(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 2}
	second := &fakeDedicatedConn{id: "B", residualCount: 1}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := prepareWith(context.Background(), connector, []int64{7}, fixedClock(time.Now()))
	if result.outcome != prepareStatusUnknown {
		t.Fatalf("outcome=%v, ожидался StatusUnknown", result.outcome)
	}
	if result.guard != nil {
		t.Fatal("Guard создан при остатке на обоих соединениях")
	}
	if result.attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.attempts, connector.acquireCalls)
	}
	for _, conn := range []*fakeDedicatedConn{first, second} {
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("соединение %s: hijack=%d close=%d release=%d", conn.id, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	}
	if len(result.closeReports) != 2 {
		t.Fatalf("CloseReport = %d, ожидалось два", len(result.closeReports))
	}
}

func TestPrepareSecondAcquireErrorStopsWithoutThirdAttempt(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: errors.New("close failed")}
	acquireErr := errors.New("второй acquire не выполнен")
	connector := &fakeConnector{
		conns: []*fakeDedicatedConn{first},
		errs:  []error{nil, acquireErr},
	}

	result := prepareWith(context.Background(), connector, []int64{3}, fixedClock(time.Now()))
	if result.outcome != prepareFailed || !errors.Is(result.err, acquireErr) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ второго Acquire", result.outcome, result.err)
	}
	if result.attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.attempts, connector.acquireCalls)
	}
	if first.hijackCalls != 1 || first.closeCalls != 1 || first.releaseCalls != 0 {
		t.Fatalf("первое соединение: hijack=%d close=%d release=%d", first.hijackCalls, first.closeCalls, first.releaseCalls)
	}
	if len(result.closeReports) != 1 || result.closeReports[0].Err == nil {
		t.Fatalf("ошибка Close потеряна: %v", result.closeReports)
	}
}

func TestPrepareCheckErrorsAreFailClosed(t *testing.T) {
	tests := []struct {
		name string
		conn *fakeDedicatedConn
	}{
		{name: "ошибка pg_locks", conn: &fakeDedicatedConn{id: "A", queryErr: errors.New("query failed")}},
		{name: "ошибка Scan", conn: &fakeDedicatedConn{id: "A", scanErr: errors.New("scan failed")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			connector := &fakeConnector{conns: []*fakeDedicatedConn{test.conn}}
			result := prepareWith(context.Background(), connector, []int64{5}, fixedClock(time.Now()))
			if result.outcome != prepareFailed || result.err == nil {
				t.Fatalf("outcome=%v err=%v, ожидался fail-closed", result.outcome, result.err)
			}
			if result.guard != nil {
				t.Fatal("Guard создан без доказательства чистоты соединения")
			}
			if test.conn.hijackCalls != 1 || test.conn.closeCalls != 1 || test.conn.releaseCalls != 0 {
				t.Fatalf("hijack=%d close=%d release=%d, соединение должно быть исключено",
					test.conn.hijackCalls, test.conn.closeCalls, test.conn.releaseCalls)
			}
			if len(result.closeReports) != 1 {
				t.Fatalf("CloseReport = %d, ожидался один", len(result.closeReports))
			}
		})
	}
}

func TestPrepareCloseErrorIsPreservedAndConnectionNotReturned(t *testing.T) {
	closeErr := errors.New("close failed")
	first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: closeErr}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := prepareWith(context.Background(), connector, []int64{11}, fixedClock(time.Now()))
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое второе соединение", result.outcome, result.err)
	}
	if first.releaseCalls != 0 {
		t.Fatalf("соединение с ошибкой Close возвращено в пул %d раз", first.releaseCalls)
	}
	if first.closeCalls != 1 {
		t.Fatalf("Close вызван %d раз, ожидался один", first.closeCalls)
	}
	if len(result.closeReports) != 1 || !errors.Is(result.closeReports[0].Err, closeErr) {
		t.Fatalf("ошибка Close не сохранена: %v", result.closeReports)
	}
}

func TestPrepareUsesIndependentContextAfterParentCancellation(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	var (
		closeCtx      context.Context
		closeCtxErr   error
		closeDeadline bool
	)
	first := &fakeDedicatedConn{
		id:       "A",
		queryErr: context.Canceled,
		onQuery:  cancelParent,
		onClose: func(ctx context.Context) {
			closeCtx = ctx
			closeCtxErr = ctx.Err()
			_, closeDeadline = ctx.Deadline()
		},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first}}

	result := prepareWith(parent, connector, []int64{13}, fixedClock(time.Now()))
	if result.outcome != prepareFailed || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("outcome=%v err=%v, ожидался fail-closed после отмены", result.outcome, result.err)
	}
	if first.hijackCalls != 1 || first.closeCalls != 1 {
		t.Fatalf("hijack=%d close=%d, небезопасное соединение не исключено", first.hijackCalls, first.closeCalls)
	}
	if closeCtx == nil {
		t.Fatal("Close не получил контекст")
	}
	if closeCtxErr != nil {
		t.Fatalf("Close получил уже завершённый контекст: %v", closeCtxErr)
	}
	if !closeDeadline {
		t.Fatal("Close выполнен без дедлайна")
	}
	if connector.acquireCalls != 1 {
		t.Fatalf("Acquire вызван %d раз после отмены родителя", connector.acquireCalls)
	}
}

func TestPrepareDoesNotAcquireAfterParentCancelled(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	connector := &fakeConnector{conns: []*fakeDedicatedConn{{id: "A"}}}

	result := prepareWith(parent, connector, []int64{17}, fixedClock(time.Now()))
	if result.outcome != prepareFailed || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ до Acquire", result.outcome, result.err)
	}
	if connector.acquireCalls != 0 {
		t.Fatalf("Acquire вызван %d раз после завершения родителя", connector.acquireCalls)
	}
}

func TestGuardRepeatExcludeAndReleaseAreNoOps(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := readyGuard(t, connector, []int64{19})

	first := g.exclude()
	second := g.exclude()
	if first.Err != nil || second.Err != nil {
		t.Fatalf("CloseReport = %v / %v", first, second)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("hijack=%d close=%d, повторное исключение запрещено", conn.hijackCalls, conn.closeCalls)
	}
	if g.state != stateExcluded {
		t.Fatalf("state = %v, ожидалось excluded", g.state)
	}
	g.release()
	if conn.releaseCalls != 0 {
		t.Fatalf("Release после исключения вернул соединение в пул %d раз", conn.releaseCalls)
	}
}

func TestGuardReleaseThenExcludeDoesNotHijack(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := readyGuard(t, connector, []int64{23})

	g.release()
	g.release()
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d, повторный Release должен быть no-op", conn.releaseCalls)
	}
	if g.state != stateReleased {
		t.Fatalf("state = %v, ожидалось released", g.state)
	}
	report := g.exclude()
	if report.Err != nil {
		t.Fatalf("CloseReport = %v, ожидался no-op", report.Err)
	}
	if conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("hijack=%d close=%d после Release", conn.hijackCalls, conn.closeCalls)
	}
}

func TestCleanupBudgetExpiresWithoutUnboundedWait(t *testing.T) {
	nowCalls := 0
	clock := func() time.Time {
		nowCalls++
		if nowCalls == 1 {
			return time.Now().Add(-10 * time.Second)
		}
		return time.Now()
	}
	var closeErr error
	first := &fakeDedicatedConn{
		id:            "A",
		residualCount: 1,
		onClose:       func(ctx context.Context) { closeErr = ctx.Err() },
	}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := prepareWith(context.Background(), connector, []int64{29}, clock)
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое второе соединение", result.outcome, result.err)
	}
	if !errors.Is(closeErr, context.DeadlineExceeded) {
		t.Fatalf("Close context err = %v, ожидался истёкший бюджет", closeErr)
	}
	if first.closeCalls != 1 || first.hijackCalls != 1 || first.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", first.hijackCalls, first.closeCalls, first.releaseCalls)
	}
	if len(result.closeReports) != 1 || !errors.Is(result.closeReports[0].Err, context.DeadlineExceeded) {
		t.Fatalf("CloseReport = %v, ожидалась ошибка истёкшего бюджета", result.closeReports)
	}
}

func TestPrepareSecondExclusionUsesOriginalCleanupDeadline(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	current := t0
	clock := func() time.Time { return current }

	var (
		firstDeadline  time.Time
		secondDeadline time.Time
		secondCalledAt time.Time
		secondHasDL    bool
	)
	first := &fakeDedicatedConn{
		id:            "A",
		residualCount: 1,
		onClose: func(ctx context.Context) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Error("первый Close выполнен без дедлайна")
				return
			}
			firstDeadline = deadline
			// Управляемые часы: между первым и вторым исключением прошло
			// 3,5 секунды, то есть от общего бюджета осталось 500 мс.
			current = t0.Add(3500 * time.Millisecond)
		},
	}
	second := &fakeDedicatedConn{
		id:            "B",
		residualCount: 1,
		onClose: func(ctx context.Context) {
			secondCalledAt = current
			secondDeadline, secondHasDL = ctx.Deadline()
		},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := prepareWith(context.Background(), connector, []int64{101}, clock)
	if result.outcome != prepareStatusUnknown || result.guard != nil {
		t.Fatalf("outcome=%v guard=%v, ожидался StatusUnknown без Guard", result.outcome, result.guard)
	}
	if result.attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.attempts, connector.acquireCalls)
	}
	for _, conn := range []*fakeDedicatedConn{first, second} {
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("соединение %s: hijack=%d close=%d release=%d, ожидалось одно исключение без возврата в пул",
				conn.id, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	}
	if firstDeadline.IsZero() {
		t.Fatal("первый Close не сохранил дедлайн")
	}
	if want := t0.Add(closeTimeout); !firstDeadline.Equal(want) {
		t.Fatalf("первый Close получил дедлайн %s, ожидался %s", firstDeadline, want)
	}
	if !secondHasDL {
		t.Fatal("второй Close выполнен без дедлайна")
	}

	budgetDeadline := t0.Add(cleanupBudgetTimeout)
	if secondDeadline.After(budgetDeadline) {
		t.Fatalf("второй Close получил дедлайн %s при исходном общем бюджете %s: создан новый полный бюджет вместо остатка %s",
			secondDeadline, budgetDeadline, budgetDeadline.Sub(secondCalledAt))
	}
	if !secondDeadline.Equal(budgetDeadline) {
		t.Fatalf("второй Close получил дедлайн %s, ожидался исходный общий дедлайн %s", secondDeadline, budgetDeadline)
	}
	if remaining := secondDeadline.Sub(secondCalledAt); remaining != 500*time.Millisecond {
		t.Fatalf("второй Close ограничен %s, ожидался остаток общего бюджета 500ms", remaining)
	}
	if len(result.closeReports) != 2 {
		t.Fatalf("CloseReport = %d, ожидалось два", len(result.closeReports))
	}
}

func TestPreparePreservesBothCloseErrors(t *testing.T) {
	errCloseA := errors.New("close A failed")
	errCloseB := errors.New("close B failed")
	first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: errCloseA}
	second := &fakeDedicatedConn{id: "B", residualCount: 1, closeErr: errCloseB}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := prepareWith(context.Background(), connector, []int64{211}, fixedClock(time.Now()))
	if result.outcome != prepareStatusUnknown || result.guard != nil {
		t.Fatalf("outcome=%v guard=%v, ожидался повторный остаток без Guard", result.outcome, result.guard)
	}
	if connector.acquireCalls != 2 || result.attempts != 2 {
		t.Fatalf("acquires=%d attempts=%d, третья попытка запрещена", connector.acquireCalls, result.attempts)
	}
	for _, conn := range []*fakeDedicatedConn{first, second} {
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("соединение %s: hijack=%d close=%d release=%d, ожидалось одно закрытие без возврата в пул",
				conn.id, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	}
	if len(result.closeReports) != 2 {
		t.Fatalf("CloseReport = %d, ожидалось ровно два", len(result.closeReports))
	}
	if result.closeReports[0].Err != errCloseA {
		t.Fatalf("первый CloseReport содержит %v, ожидалась причина errCloseA", result.closeReports[0].Err)
	}
	if result.closeReports[1].Err != errCloseB {
		t.Fatalf("второй CloseReport содержит %v, ожидалась причина errCloseB", result.closeReports[1].Err)
	}
	if result.closeReports[0].Err == result.closeReports[1].Err {
		t.Fatal("ошибки обоих соединений слились в одну причину")
	}
}

func TestPrepareGuardOwnsIndependentKeyCopy(t *testing.T) {
	keys := []int64{1 << 40, 9}
	original := append([]int64(nil), keys...)
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := prepareWith(context.Background(), connector, keys, fixedClock(time.Now()))
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое соединение", result.outcome, result.err)
	}
	if !reflect.DeepEqual(keys, original) {
		t.Fatalf("подготовка изменила входной срез: %v, ожидался %v", keys, original)
	}
	g := result.guard
	if !reflect.DeepEqual(g.keys, original) {
		t.Fatalf("Guard.keys = %v, ожидался исходный порядок %v", g.keys, original)
	}

	// Мутация среза вызывающей стороны после подготовки не должна менять
	// сохранённый набор и не должна создавать дубликаты внутри Guard.
	keys[0] = original[1]
	keys[1] = original[1]
	keys = append(keys, 31337)
	if !reflect.DeepEqual(g.keys, original) {
		t.Fatalf("изменение входного среза изменило Guard.keys: %v, ожидался %v", g.keys, original)
	}
	seen := make(map[int64]struct{}, len(g.keys))
	for _, key := range g.keys {
		if _, ok := seen[key]; ok {
			t.Fatalf("Guard.keys содержит дубликат %d: %v", key, g.keys)
		}
		seen[key] = struct{}{}
	}
	if len(g.keys) != len(original) {
		t.Fatalf("Guard.keys содержит %d ключей, ожидалось %d", len(g.keys), len(original))
	}

	g.release()
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d, ожидалось корректное завершение владения", conn.releaseCalls)
	}
	if conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("hijack=%d close=%d, чистое соединение не должно исключаться", conn.hijackCalls, conn.closeCalls)
	}
}

func TestOperationalOrderOnResidual(t *testing.T) {
	order := []string{}
	first := &fakeDedicatedConn{id: "A", residualCount: 1, order: &order}
	second := &fakeDedicatedConn{id: "B", order: &order}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}, order: &order}

	result := prepareWith(context.Background(), connector, []int64{31}, fixedClock(time.Now()))
	if result.outcome != prepareReady {
		t.Fatalf("outcome=%v err=%v", result.outcome, result.err)
	}
	want := []string{
		"acquire",
		"A:query",
		"A:hijack",
		"A:close",
		"acquire",
		"B:query",
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("порядок = %v, ожидался %v", order, want)
	}
}
