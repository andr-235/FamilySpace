package pgadvisory

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// fakeRow — управляемый pgx.Row для проверки QueryRow/Scan.
type fakeRow struct {
	value any
	err   error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return errors.New("неожиданное число аргументов Scan")
	}
	switch target := dest[0].(type) {
	case *int64:
		value, ok := r.value.(int64)
		if !ok {
			return fmt.Errorf("значение %T не является int64", r.value)
		}
		*target = value
	case *bool:
		value, ok := r.value.(bool)
		if !ok {
			return fmt.Errorf("значение %T не является bool", r.value)
		}
		*target = value
	default:
		return fmt.Errorf("неожиданный тип аргумента Scan: %T", dest[0])
	}
	return nil
}

type fakeResult struct {
	value bool
	err   error
}

type fakeDedicatedConn struct {
	id string

	// residualCount — результат проверки pg_locks.
	residualCount int64
	residualErr   error

	// acquisitions и unlocks задают последовательные результаты SQL.
	acquisitions []fakeResult
	unlocks      []fakeResult

	// handler позволяет динамически вернуть результат, включая отмену
	// контекста во время чтения.
	handler func(sql string, args []any) (fakeRow, bool)
	onQuery func(sql string, args []any)

	queryCalls  int
	acquireCall int
	unlockCall  int

	acquireKeys []int64
	unlockKeys  []int64

	releaseCalls int
	hijackCalls  int
	closeCalls   int

	closeErr error
	onClose  func(context.Context)

	lastSQL       string
	lastArgs      []any
	queryContexts []fakeQueryContext
	order         *[]string
}

type fakeQueryContext struct {
	sql         string
	ctx         context.Context
	errAtQuery  error
	deadline    time.Time
	hasDeadline bool
}

func (c *fakeDedicatedConn) queryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.queryCalls++
	c.lastSQL = sql
	c.lastArgs = args
	entry := fakeQueryContext{sql: sql, ctx: ctx, errAtQuery: ctx.Err()}
	entry.deadline, entry.hasDeadline = ctx.Deadline()
	c.queryContexts = append(c.queryContexts, entry)
	if c.onQuery != nil {
		c.onQuery(sql, args)
	}
	if c.handler != nil {
		if row, ok := c.handler(sql, args); ok {
			return row
		}
	}

	switch sql {
	case residualLocksSQL:
		c.record("residual")
		return fakeRow{value: c.residualCount, err: c.residualErr}
	case acquireLockSQL:
		key := firstInt64(args)
		c.acquireKeys = append(c.acquireKeys, key)
		c.record("acquire")
		index := c.acquireCall
		c.acquireCall++
		if index < len(c.acquisitions) {
			result := c.acquisitions[index]
			return fakeRow{value: result.value, err: result.err}
		}
		return fakeRow{value: true}
	case unlockLockSQL:
		key := firstInt64(args)
		c.unlockKeys = append(c.unlockKeys, key)
		c.record("unlock")
		index := c.unlockCall
		c.unlockCall++
		if index < len(c.unlocks) {
			result := c.unlocks[index]
			return fakeRow{value: result.value, err: result.err}
		}
		return fakeRow{value: true}
	default:
		return fakeRow{err: fmt.Errorf("неожиданный SQL: %s", sql)}
	}
}

func firstInt64(args []any) int64 {
	if len(args) != 1 {
		return 0
	}
	key, _ := args[0].(int64)
	return key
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
	// Честно возвращаем ошибку контекста: ожидание ограничено бюджетом.
	return ctx.Err()
}

type fakeConnector struct {
	conns []*fakeDedicatedConn
	errs  []error

	// onAcquire позволяет смоделировать медленное получение соединения,
	// включая перевод управляемых часов без реального ожидания.
	onAcquire func()

	acquireCalls int
	order        *[]string
}

func (f *fakeConnector) acquire(ctx context.Context) (dedicatedConn, error) {
	f.acquireCalls++
	if f.order != nil {
		*f.order = append(*f.order, "acquire")
	}
	if f.onAcquire != nil {
		f.onAcquire()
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

type testClock struct {
	at time.Time
}

func (c *testClock) now() time.Time {
	return c.at
}

func mustAcquire(t *testing.T, connector *fakeConnector, keys []int64) AcquireResult {
	t.Helper()
	result := acquireWith(context.Background(), connector, keys, fixedClock(time.Now()))
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("захват не завершился успешно: outcome=%v err=%v", result.Outcome, result.Err)
	}
	return result
}

func TestAcquireRejectsInvalidKeySetBeforePool(t *testing.T) {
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
			result := acquireWith(context.Background(), connector, test.keys, fixedClock(time.Now()))
			if !errors.Is(result.Err, test.want) {
				t.Fatalf("err = %v, ожидался %v", result.Err, test.want)
			}
			if result.Outcome != AcquireFailed || result.Guard != nil {
				t.Fatalf("outcome=%v guard=%v, ожидался отказ без соединения", result.Outcome, result.Guard)
			}
			if connector.acquireCalls != 0 {
				t.Fatalf("Acquire вызван %d раз при недопустимом наборе", connector.acquireCalls)
			}
			if connector.conns[0].queryCalls != 0 {
				t.Fatalf("SQL выполнен %d раз при недопустимом наборе", connector.conns[0].queryCalls)
			}
		})
	}
}

func TestAcquireNilPoolIsRejected(t *testing.T) {
	result := Acquire(context.Background(), nil, 1)
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, ErrNoPool) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ без пула", result.Outcome, result.Err)
	}
}

func TestAcquireFirstAcquireErrorLeavesNoConnection(t *testing.T) {
	acquireErr := errors.New("pool недоступен")
	connector := &fakeConnector{errs: []error{acquireErr}}
	result := acquireWith(context.Background(), connector, []int64{1}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, acquireErr) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ Acquire", result.Outcome, result.Err)
	}
	if result.Guard != nil || result.Attempts != 1 {
		t.Fatalf("guard=%v attempts=%d, ожидалось отсутствие соединения и одна попытка", result.Guard, result.Attempts)
	}
	if len(result.CloseReports) != 0 {
		t.Fatalf("CloseReport = %v, ожидался пустой отчёт", result.CloseReports)
	}
	if result.Reason != ReasonPostgresUnavailable {
		t.Fatalf("reason=%q, ожидался %q", result.Reason, ReasonPostgresUnavailable)
	}
}

func TestAcquireCleanConnectionKeepsOrderAndAcquiresAllKeys(t *testing.T) {
	order := []string{}
	conn := &fakeDedicatedConn{id: "A", order: &order}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}, order: &order}
	keys := []int64{9, 1, -3, 1 << 40}

	result := mustAcquire(t, connector, keys)
	if result.Attempts != 1 || len(result.CloseReports) != 0 {
		t.Fatalf("attempts=%d reports=%v, ожидалась одна попытка без исключения", result.Attempts, result.CloseReports)
	}
	if conn.hijackCalls != 0 || conn.closeCalls != 0 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d, чистое соединение не должно исключаться или освобождаться",
			conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
	if !reflect.DeepEqual(result.Guard.inner.keys, keys) {
		t.Fatalf("keys = %v, ожидался исходный порядок %v", result.Guard.inner.keys, keys)
	}
	if !reflect.DeepEqual(result.Guard.inner.acquired, keys) {
		t.Fatalf("acquired = %v, ожидался исходный порядок %v", result.Guard.inner.acquired, keys)
	}
	if conn.queryCalls != 1+len(keys) {
		t.Fatalf("SQL выполнен %d раз, ожидалось %d", conn.queryCalls, 1+len(keys))
	}
	if conn.lastSQL != acquireLockSQL {
		t.Fatalf("последний SQL = %q, ожидался acquire", conn.lastSQL)
	}
	if !reflect.DeepEqual(conn.acquireKeys, keys) {
		t.Fatalf("порядок захвата = %v, ожидался %v", conn.acquireKeys, keys)
	}
	wantOrder := []string{"acquire", "A:residual", "A:acquire", "A:acquire", "A:acquire", "A:acquire"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("порядок операций = %v, ожидался %v", order, wantOrder)
	}
}

func TestAcquireFirstResidualExcludesExactlyOnce(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 1}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := mustAcquire(t, connector, []int64{42})
	if result.Attempts != 2 {
		t.Fatalf("attempts=%d, ожидалось ровно две попытки", result.Attempts)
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
	if len(result.CloseReports) != 1 || result.CloseReports[0].Err != nil {
		t.Fatalf("CloseReport = %v, ожидался один успешный отчёт", result.CloseReports)
	}
}

func TestAcquireResidualOnBothAttemptsIsUnknown(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 2}
	second := &fakeDedicatedConn{id: "B", residualCount: 1}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(context.Background(), connector, []int64{7}, fixedClock(time.Now()))
	if result.Outcome != AcquireUnknown || !errors.Is(result.Err, ErrResidualLocks) {
		t.Fatalf("outcome=%v err=%v, ожидался Unknown", result.Outcome, result.Err)
	}
	if result.Guard != nil {
		t.Fatal("Guard создан при остатке на обоих соединениях")
	}
	if result.Attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.Attempts, connector.acquireCalls)
	}
	for _, conn := range []*fakeDedicatedConn{first, second} {
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("соединение %s: hijack=%d close=%d release=%d", conn.id, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	}
	if len(result.CloseReports) != 2 {
		t.Fatalf("CloseReport = %d, ожидалось два", len(result.CloseReports))
	}
}

func TestAcquireSecondAcquireErrorStopsWithoutThirdAttempt(t *testing.T) {
	first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: errors.New("close failed")}
	acquireErr := errors.New("второй acquire не выполнен")
	connector := &fakeConnector{
		conns: []*fakeDedicatedConn{first},
		errs:  []error{nil, acquireErr},
	}

	result := acquireWith(context.Background(), connector, []int64{3}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, acquireErr) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ второго Acquire", result.Outcome, result.Err)
	}
	if result.Attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.Attempts, connector.acquireCalls)
	}
	if first.hijackCalls != 1 || first.closeCalls != 1 || first.releaseCalls != 0 {
		t.Fatalf("первое соединение: hijack=%d close=%d release=%d", first.hijackCalls, first.closeCalls, first.releaseCalls)
	}
	if len(result.CloseReports) != 1 || result.CloseReports[0].Err == nil {
		t.Fatalf("ошибка Close потеряна: %v", result.CloseReports)
	}
}

func TestAcquireCheckErrorsAreFailClosed(t *testing.T) {
	tests := []struct {
		name string
		conn *fakeDedicatedConn
	}{
		{name: "ошибка pg_locks", conn: &fakeDedicatedConn{id: "A", residualErr: errors.New("query failed")}},
		{name: "ошибка Scan", conn: &fakeDedicatedConn{id: "A", residualErr: errors.New("scan failed")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			connector := &fakeConnector{conns: []*fakeDedicatedConn{test.conn}}
			result := acquireWith(context.Background(), connector, []int64{5}, fixedClock(time.Now()))
			if result.Outcome != AcquireFailed || result.Err == nil {
				t.Fatalf("outcome=%v err=%v, ожидался fail-closed", result.Outcome, result.Err)
			}
			if result.Guard != nil {
				t.Fatal("Guard создан без доказательства чистоты соединения")
			}
			if test.conn.hijackCalls != 1 || test.conn.closeCalls != 1 || test.conn.releaseCalls != 0 {
				t.Fatalf("hijack=%d close=%d release=%d, соединение должно быть исключено",
					test.conn.hijackCalls, test.conn.closeCalls, test.conn.releaseCalls)
			}
			if len(result.CloseReports) != 1 {
				t.Fatalf("CloseReport = %d, ожидался один", len(result.CloseReports))
			}
		})
	}
}

func TestAcquireCloseErrorIsPreservedAndConnectionNotReturned(t *testing.T) {
	closeErr := errors.New("close failed")
	first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: closeErr}
	second := &fakeDedicatedConn{id: "B"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := mustAcquire(t, connector, []int64{11})
	if first.releaseCalls != 0 {
		t.Fatalf("соединение с ошибкой Close возвращено в пул %d раз", first.releaseCalls)
	}
	if first.closeCalls != 1 {
		t.Fatalf("Close вызван %d раз, ожидался один", first.closeCalls)
	}
	if len(result.CloseReports) != 1 || !errors.Is(result.CloseReports[0].Err, closeErr) {
		t.Fatalf("ошибка Close не сохранена: %v", result.CloseReports)
	}
	result.Guard.Release()
}

func TestAcquireUsesIndependentContextAfterParentCancellation(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	var (
		closeCtx      context.Context
		closeCtxErr   error
		closeDeadline bool
	)
	first := &fakeDedicatedConn{
		id: "A",
		handler: func(sql string, _ []any) (fakeRow, bool) {
			if sql == residualLocksSQL {
				cancelParent()
				return fakeRow{err: context.Canceled}, true
			}
			return fakeRow{}, false
		},
		onClose: func(ctx context.Context) {
			closeCtx = ctx
			closeCtxErr = ctx.Err()
			_, closeDeadline = ctx.Deadline()
		},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first}}

	result := acquireWith(parent, connector, []int64{13}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("outcome=%v err=%v, ожидался fail-closed после отмены", result.Outcome, result.Err)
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

func TestAcquireDoesNotAcquireAfterParentCancelled(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	connector := &fakeConnector{conns: []*fakeDedicatedConn{{id: "A"}}}

	result := acquireWith(parent, connector, []int64{17}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ до Acquire", result.Outcome, result.Err)
	}
	if connector.acquireCalls != 0 {
		t.Fatalf("Acquire вызван %d раз после завершения родителя", connector.acquireCalls)
	}
}

// TestExclusionCloseIsBoundedByAllocatedReserve фиксирует замену абсолютного
// дедлайна: первое исключение выделяет 1 секунду от fake-часов, поэтому при
// часах в прошлом Close получает уже истёкший контекст и не ждёт. Повторный
// Acquire использует тот же остаток бюджета и не создаёт новый.
func TestExclusionCloseIsBoundedByAllocatedReserve(t *testing.T) {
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

	result := acquireWith(context.Background(), connector, []int64{29}, clock)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое второе соединение", result.Outcome, result.Err)
	}
	if !errors.Is(closeErr, context.DeadlineExceeded) {
		t.Fatalf("Close context err = %v, ожидался истёкший бюджет", closeErr)
	}
	if first.closeCalls != 1 || first.hijackCalls != 1 || first.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", first.hijackCalls, first.closeCalls, first.releaseCalls)
	}
	if len(result.CloseReports) != 1 || !errors.Is(result.CloseReports[0].Err, context.DeadlineExceeded) {
		t.Fatalf("CloseReport = %v, ожидалась ошибка истёкшего выделенного интервала", result.CloseReports)
	}
	if got, want := result.Guard.inner.budget.remaining, cleanupBudgetTimeout-closeTimeout; got != want {
		t.Fatalf("остаток бюджета = %s, ожидался %s после одного исключения", got, want)
	}
}

// TestSecondExclusionAllocatesFromRemainingBudget фиксирует новую модель:
// каждое предварительное исключение списывает свою 1 секунду из сохранённого
// остатка. Второе исключение получает полную 1 секунду от текущего момента, а
// не остаток старого абсолютного дедлайна.
func TestSecondExclusionAllocatesFromRemainingBudget(t *testing.T) {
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
			// Между первым и вторым исключением прошло 3,5 секунды.
			// Бюджет хранится как длительность: после первого исключения
			// осталось 3 секунды, поэтому второе получает свою 1 секунду.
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

	result := acquireWith(context.Background(), connector, []int64{101}, clock)
	if result.Outcome != AcquireUnknown || result.Guard != nil {
		t.Fatalf("outcome=%v guard=%v, ожидался Unknown без Guard", result.Outcome, result.Guard)
	}
	if result.Attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.Attempts, connector.acquireCalls)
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

	if want := secondCalledAt.Add(closeTimeout); !secondDeadline.Equal(want) {
		t.Fatalf("второй Close получил дедлайн %s, ожидался %s (полная секунда из остатка бюджета)",
			secondDeadline, want)
	}
	if oldAbsolute := t0.Add(cleanupBudgetTimeout); secondDeadline.Equal(oldAbsolute) {
		t.Fatalf("второй Close получил старый абсолютный дедлайн %s: бюджет снова хранится как дедлайн", oldAbsolute)
	}
	if remaining := secondDeadline.Sub(secondCalledAt); remaining != closeTimeout {
		t.Fatalf("второй Close ограничен %s, ожидалась одна секунда", remaining)
	}
	if len(result.CloseReports) != 2 {
		t.Fatalf("CloseReport = %d, ожидалось два", len(result.CloseReports))
	}
}

func TestAcquirePreservesBothCloseErrors(t *testing.T) {
	errCloseA := errors.New("close A failed")
	errCloseB := errors.New("close B failed")
	first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: errCloseA}
	second := &fakeDedicatedConn{id: "B", residualCount: 1, closeErr: errCloseB}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(context.Background(), connector, []int64{211}, fixedClock(time.Now()))
	if result.Outcome != AcquireUnknown || result.Guard != nil {
		t.Fatalf("outcome=%v guard=%v, ожидался повторный остаток без Guard", result.Outcome, result.Guard)
	}
	if connector.acquireCalls != 2 || result.Attempts != 2 {
		t.Fatalf("acquires=%d attempts=%d, третья попытка запрещена", connector.acquireCalls, result.Attempts)
	}
	for _, conn := range []*fakeDedicatedConn{first, second} {
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("соединение %s: hijack=%d close=%d release=%d, ожидалось одно закрытие без возврата в пул",
				conn.id, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	}
	if len(result.CloseReports) != 2 {
		t.Fatalf("CloseReport = %d, ожидалось ровно два", len(result.CloseReports))
	}
	if result.CloseReports[0].Err != errCloseA {
		t.Fatalf("первый CloseReport содержит %v, ожидалась причина errCloseA", result.CloseReports[0].Err)
	}
	if result.CloseReports[1].Err != errCloseB {
		t.Fatalf("второй CloseReport содержит %v, ожидалась причина errCloseB", result.CloseReports[1].Err)
	}
	if result.CloseReports[0].Err == result.CloseReports[1].Err {
		t.Fatal("ошибки обоих соединений слились в одну причину")
	}
}

func TestAcquireGuardOwnsIndependentKeyCopy(t *testing.T) {
	keys := []int64{1 << 40, 9}
	original := append([]int64(nil), keys...)
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := mustAcquire(t, connector, keys)
	if !reflect.DeepEqual(keys, original) {
		t.Fatalf("захват изменил входной срез: %v, ожидался %v", keys, original)
	}
	g := result.Guard
	if !reflect.DeepEqual(g.inner.keys, original) {
		t.Fatalf("Guard.keys = %v, ожидался исходный порядок %v", g.inner.keys, original)
	}

	keys[0] = original[1]
	keys[1] = original[1]
	keys = append(keys, 31337)
	if !reflect.DeepEqual(g.inner.keys, original) {
		t.Fatalf("изменение входного среза изменило Guard.keys: %v, ожидался %v", g.inner.keys, original)
	}
	if !reflect.DeepEqual(g.inner.acquired, original) {
		t.Fatalf("изменение входного среза изменило Guard.acquired: %v, ожидался %v", g.inner.acquired, original)
	}

	report := g.Release()
	if !report.OK {
		t.Fatalf("Release = %+v, ожидался успех", report)
	}
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d, ожидалось корректное завершение владения", conn.releaseCalls)
	}
	if conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("hijack=%d close=%d, чистое соединение не должно исключаться", conn.hijackCalls, conn.closeCalls)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{9, 1 << 40}) {
		t.Fatalf("unlockKeys = %v, ожидался обратный порядок", conn.unlockKeys)
	}
}

func TestOperationalOrderOnResidual(t *testing.T) {
	order := []string{}
	first := &fakeDedicatedConn{id: "A", residualCount: 1, order: &order}
	second := &fakeDedicatedConn{id: "B", order: &order}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}, order: &order}

	result := mustAcquire(t, connector, []int64{31})
	want := []string{
		"acquire",
		"A:residual",
		"A:hijack",
		"A:close",
		"acquire",
		"B:residual",
		"B:acquire",
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("порядок = %v, ожидался %v", order, want)
	}
	result.Guard.Release()
}

func TestAcquireDesignScenarios(t *testing.T) {
	networkErr := errors.New("network lost")

	t.Run("1 ошибка pool.Acquire", func(t *testing.T) {
		connector := &fakeConnector{errs: []error{errors.New("pool unavailable")}}
		result := acquireWith(context.Background(), connector, []int64{1, 2}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || result.Attempts != 1 || result.Guard != nil {
			t.Fatalf("result=%+v", result)
		}
		if len(result.CloseReports) != 0 {
			t.Fatalf("CloseReports=%v", result.CloseReports)
		}
	})

	t.Run("2 первый ключ занят", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", acquisitions: []fakeResult{{value: false}}}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
		if result.Outcome != AcquireBusy || !result.Busy || result.Key != 10 || !result.HasKey {
			t.Fatalf("result=%+v", result)
		}
		if conn.acquireCall != 1 || conn.unlockCall != 0 || conn.releaseCalls != 1 || conn.hijackCalls != 0 {
			t.Fatalf("acquire=%d unlock=%d release=%d hijack=%d", conn.acquireCall, conn.unlockCall, conn.releaseCalls, conn.hijackCalls)
		}
	})

	t.Run("3 ошибка первого захвата", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", acquisitions: []fakeResult{{err: networkErr}}}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || result.Key != 10 || !errors.Is(result.Err, networkErr) {
			t.Fatalf("result=%+v", result)
		}
		if conn.unlockCall != 0 || conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
			t.Fatalf("unlock=%d release=%d hijack=%d close=%d", conn.unlockCall, conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
		}
	})

	t.Run("4 первый захвачен, второй занят", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", acquisitions: []fakeResult{{value: true}, {value: false}}}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
		if result.Outcome != AcquireBusy || result.Key != 20 || result.Release == nil || !result.Release.OK {
			t.Fatalf("result=%+v", result)
		}
		if !reflect.DeepEqual(conn.unlockKeys, []int64{10}) {
			t.Fatalf("unlockKeys=%v", conn.unlockKeys)
		}
		if conn.releaseCalls != 1 || conn.hijackCalls != 0 {
			t.Fatalf("release=%d hijack=%d", conn.releaseCalls, conn.hijackCalls)
		}
	})

	t.Run("5 ошибка второго захвата", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", acquisitions: []fakeResult{{value: true}, {err: networkErr}}}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || result.Key != 20 || !errors.Is(result.Err, networkErr) {
			t.Fatalf("result=%+v", result)
		}
		if len(conn.unlockKeys) != 0 {
			t.Fatalf("первый ключ разблокирован при неизвестном втором: %v", conn.unlockKeys)
		}
		if conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
			t.Fatalf("release=%d hijack=%d close=%d", conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
		}
	})

	t.Run("6 оба ключа захвачены", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A"}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := mustAcquire(t, connector, []int64{10, 20})
		if !reflect.DeepEqual(result.Guard.inner.acquired, []int64{10, 20}) {
			t.Fatalf("acquired=%v", result.Guard.inner.acquired)
		}
		if conn.releaseCalls != 0 || conn.hijackCalls != 0 {
			t.Fatalf("release=%d hijack=%d", conn.releaseCalls, conn.hijackCalls)
		}
		result.Guard.Release()
	})

	t.Run("7 отмена между захватами", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		conn := &fakeDedicatedConn{id: "A"}
		conn.onQuery = func(sql string, args []any) {
			if sql == acquireLockSQL && firstInt64(args) == 10 {
				cancelParent()
			}
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(parent, connector, []int64{10, 20}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || result.Key != 20 || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("result=%+v", result)
		}
		if !reflect.DeepEqual(conn.acquireKeys, []int64{10}) {
			t.Fatalf("после отмены отправлены команды захвата: %v", conn.acquireKeys)
		}
		if len(conn.unlockKeys) != 0 {
			t.Fatalf("unlock после отмены между захватами: %v", conn.unlockKeys)
		}
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	})

	t.Run("8 потеря сети при захвате", func(t *testing.T) {
		conn := &fakeDedicatedConn{id: "A", acquisitions: []fakeResult{{value: true}, {err: networkErr}}}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
		result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))
		if result.Outcome != AcquireUnknown || result.Reason != ReasonAdvisoryAcquireUnknown {
			t.Fatalf("result=%+v", result)
		}
		if len(conn.unlockKeys) != 0 || conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
			t.Fatalf("unlock=%v release=%d hijack=%d close=%d", conn.unlockKeys, conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
		}
	})
}

func TestAcquireBusySecondKeyCleanupFailureIsNotSafeBusy(t *testing.T) {
	conn := &fakeDedicatedConn{
		id:           "A",
		acquisitions: []fakeResult{{value: true}, {value: false}},
		unlocks:      []fakeResult{{value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10, 20}, fixedClock(time.Now()))

	if result.Outcome != AcquireFailed || !result.Busy || result.Key != 20 {
		t.Fatalf("result=%+v, ожидался неуспешный cleanup после занятости", result)
	}
	if result.Release == nil || result.Release.OK || !result.Release.UnlockFalse {
		t.Fatalf("Release=%+v", result.Release)
	}
	if result.Release.FailedKey != 10 || !result.Release.HasFailedKey {
		t.Fatalf("FailedKey=%d Has=%v", result.Release.FailedKey, result.Release.HasFailedKey)
	}
	if !result.Release.Excluded || conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("release=%d hijack=%d close=%d report=%+v", conn.releaseCalls, conn.hijackCalls, conn.closeCalls, result.Release)
	}
	if len(result.CloseReports) != 1 {
		t.Fatalf("CloseReports=%v", result.CloseReports)
	}
}

func TestAcquireCancellationBeforeFirstCaptureReleasesCleanConnection(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	conn := &fakeDedicatedConn{
		id: "A",
		onQuery: func(sql string, _ []any) {
			if sql == residualLocksSQL {
				cancelParent()
			}
		},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(parent, connector, []int64{10}, fixedClock(time.Now()))

	if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("result=%+v", result)
	}
	if len(conn.acquireKeys) != 0 {
		t.Fatalf("после отмены отправлены команды захвата: %v", conn.acquireKeys)
	}
	if conn.releaseCalls != 1 || conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("release=%d hijack=%d close=%d, чистое соединение должно вернуться в пул",
			conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}
}

func TestAcquireCancellationDuringReadIsUnknown(t *testing.T) {
	conn := &fakeDedicatedConn{
		id: "A",
		handler: func(sql string, _ []any) (fakeRow, bool) {
			if sql == acquireLockSQL {
				return fakeRow{err: context.Canceled}, true
			}
			return fakeRow{}, false
		},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(time.Now()))

	if result.Outcome != AcquireUnknown || !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("result=%+v", result)
	}
	if result.Reason != ReasonAdvisoryAcquireUnknown {
		t.Fatalf("reason=%q", result.Reason)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
}

func TestGuardReleaseReverseOrderAndIdempotent(t *testing.T) {
	order := []string{}
	conn := &fakeDedicatedConn{id: "A", order: &order}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := mustAcquire(t, connector, []int64{10, 20, 30})
	g := result.Guard
	order = nil
	conn.order = &order

	first := g.Release()
	if !first.OK {
		t.Fatalf("Release = %+v", first)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{30, 20, 10}) {
		t.Fatalf("unlockKeys = %v, ожидался обратный порядок", conn.unlockKeys)
	}
	want := []string{"A:unlock", "A:unlock", "A:unlock", "A:release"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("порядок = %v, ожидался %v", order, want)
	}
	if conn.releaseCalls != 1 || conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("release=%d hijack=%d close=%d", conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}
	if g.inner.state != stateReleased {
		t.Fatalf("state=%v, ожидалось released", g.inner.state)
	}

	second := g.Release()
	if !second.OK {
		t.Fatalf("повторный Release = %+v", second)
	}
	if len(conn.unlockKeys) != 3 || conn.releaseCalls != 1 || conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("повторный Release выполнил SQL/Release: unlock=%v release=%d hijack=%d close=%d",
			conn.unlockKeys, conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}
}

func TestGuardReleaseUnlockFalseStopsAndPreservesReport(t *testing.T) {
	conn := &fakeDedicatedConn{
		id:      "A",
		unlocks: []fakeResult{{value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{10, 20, 30}).Guard

	first := g.Release()
	if first.OK || !first.UnlockFalse || !first.Excluded {
		t.Fatalf("Release = %+v", first)
	}
	if first.FailedKey != 30 || !first.HasFailedKey || first.Reason != ReasonAdvisoryUnlockFalse {
		t.Fatalf("FailedKey=%d Has=%v Reason=%q", first.FailedKey, first.HasFailedKey, first.Reason)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{30}) {
		t.Fatalf("unlockKeys = %v, после false остальные unlock запрещены", conn.unlockKeys)
	}
	if conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("release=%d hijack=%d close=%d", conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}

	second := g.Release()
	if !reflect.DeepEqual(second, first) {
		t.Fatalf("повторный Release = %+v, ожидался первоначальный отчёт %+v", second, first)
	}
	if len(conn.unlockKeys) != 1 || conn.closeCalls != 1 {
		t.Fatalf("повторный Release выполнил операции: unlock=%v close=%d", conn.unlockKeys, conn.closeCalls)
	}
}

func TestGuardReleaseFalseOnZeroKeyHasFailedKey(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A", unlocks: []fakeResult{{value: false}}}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{0}).Guard

	report := g.Release()
	if report.OK || !report.UnlockFalse {
		t.Fatalf("Release = %+v", report)
	}
	if report.FailedKey != 0 || !report.HasFailedKey {
		t.Fatalf("FailedKey=%d HasFailedKey=%v, ключ 0 должен быть различим", report.FailedKey, report.HasFailedKey)
	}
}

func TestGuardReleaseUnlockFalseOnLaterKeyStops(t *testing.T) {
	conn := &fakeDedicatedConn{
		id:      "A",
		unlocks: []fakeResult{{value: true}, {value: false}},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{10, 20, 30}).Guard

	report := g.Release()
	if report.OK || !report.UnlockFalse || report.FailedKey != 20 {
		t.Fatalf("Release = %+v", report)
	}
	if !reflect.DeepEqual(conn.unlockKeys, []int64{30, 20}) {
		t.Fatalf("unlockKeys = %v, ключ 10 не должен разблокироваться", conn.unlockKeys)
	}
}

func TestGuardReleaseUnlockErrorStops(t *testing.T) {
	tests := []struct {
		name    string
		unlocks []fakeResult
		wantKey int64
		wantErr error
	}{
		{
			name:    "ошибка первого unlock",
			unlocks: []fakeResult{{err: errors.New("query failed")}},
			wantKey: 30,
		},
		{
			name:    "ошибка Scan",
			unlocks: []fakeResult{{err: errors.New("scan failed")}},
			wantKey: 30,
		},
		{
			name:    "таймаут",
			unlocks: []fakeResult{{err: context.DeadlineExceeded}},
			wantKey: 30,
		},
		{
			name:    "ошибка последующего unlock",
			unlocks: []fakeResult{{value: true}, {err: errors.New("second failed")}},
			wantKey: 20,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conn := &fakeDedicatedConn{id: "A", unlocks: test.unlocks}
			connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
			g := mustAcquire(t, connector, []int64{10, 20, 30}).Guard

			report := g.Release()
			if report.OK || report.UnlockError == nil || report.UnlockFalse {
				t.Fatalf("Release = %+v", report)
			}
			if report.FailedKey != test.wantKey || !report.HasFailedKey {
				t.Fatalf("FailedKey=%d, ожидался %d", report.FailedKey, test.wantKey)
			}
			if report.Reason != ReasonAdvisoryUnlockFailed {
				t.Fatalf("Reason=%q", report.Reason)
			}
			if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
				t.Fatalf("hijack=%d close=%d release=%d", conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
			}
			if len(conn.unlockKeys) != len(test.unlocks) {
				t.Fatalf("unlockKeys=%v, после первой ошибки дальнейшие unlock запрещены", conn.unlockKeys)
			}
		})
	}
}

func TestGuardReleaseCloseErrorPreserved(t *testing.T) {
	closeErr := errors.New("close failed")
	conn := &fakeDedicatedConn{
		id:       "A",
		unlocks:  []fakeResult{{value: false}},
		closeErr: closeErr,
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{10}).Guard

	report := g.Release()
	if report.OK || !report.UnlockFalse || !report.Excluded {
		t.Fatalf("Release = %+v", report)
	}
	if !errors.Is(report.CloseError, closeErr) {
		t.Fatalf("CloseError=%v, ожидалась %v", report.CloseError, closeErr)
	}
	if errors.Is(report.UnlockError, closeErr) {
		t.Fatal("ошибка Close перезаписала UnlockError")
	}
	if conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("close=%d release=%d", conn.closeCalls, conn.releaseCalls)
	}
}

func TestGuardReleaseAfterParentCancelUsesIndependentContext(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(parent, connector, []int64{10}, fixedClock(time.Now()))
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("result=%+v", result)
	}
	conn.queryContexts = nil
	cancelParent()

	report := result.Guard.Release()
	if !report.OK {
		t.Fatalf("Release = %+v, cleanup не должен зависеть от отменённого родителя", report)
	}
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d", conn.releaseCalls)
	}
	var unlockQuery *fakeQueryContext
	for i := range conn.queryContexts {
		if conn.queryContexts[i].sql == unlockLockSQL {
			unlockQuery = &conn.queryContexts[i]
		}
	}
	if unlockQuery == nil {
		t.Fatal("unlock не был выполнен")
	}
	if unlockQuery.errAtQuery != nil {
		t.Fatalf("unlock получил завершённый контекст: %v", unlockQuery.errAtQuery)
	}
	if !unlockQuery.hasDeadline {
		t.Fatal("unlock выполнен без дедлайна")
	}
}

// TestReleaseComputesBudgetFromReleaseStart фиксирует устранённый дефект:
// терминальный дедлайн вычисляется от момента Release, а не от Acquire.
// Владение 120 секунд не уменьшает сохранённый остаток.
func TestReleaseComputesBudgetFromReleaseStart(t *testing.T) {
	t0 := time.Now()
	clock := &testClock{at: t0}
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(context.Background(), connector, []int64{10, 20}, clock.now)
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}
	conn.queryContexts = nil
	clock.at = t0.Add(120 * time.Second)

	if got := result.Guard.inner.budget.remaining; got != cleanupBudgetTimeout {
		t.Fatalf("остаток бюджета после владения 120 с = %s, ожидался %s", got, cleanupBudgetTimeout)
	}

	report := result.Guard.Release()
	if !report.OK {
		t.Fatalf("Release = %+v", report)
	}
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d", conn.releaseCalls)
	}

	var unlockDeadlines []time.Time
	for _, query := range conn.queryContexts {
		if query.sql != unlockLockSQL {
			continue
		}
		if !query.hasDeadline {
			t.Fatal("unlock выполнен без дедлайна")
		}
		unlockDeadlines = append(unlockDeadlines, query.deadline)
	}
	if len(unlockDeadlines) != 2 {
		t.Fatalf("unlock deadlines = %d, ожидалось два", len(unlockDeadlines))
	}
	want := clock.at.Add(unlockTimeout)
	for i, deadline := range unlockDeadlines {
		if !deadline.Equal(want) {
			t.Fatalf("unlock %d получил дедлайн %s, ожидался %s (от начала Release)", i, deadline, want)
		}
	}
}

// TestReleaseWithExhaustedBudgetSkipsUnlockAndExcludes проверяет защитную
// границу нулевого остатка: новые unlock не отправляются, соединение
// исключается, причиной остаётся исчерпание бюджета, а не ложный успех.
func TestReleaseWithExhaustedBudgetSkipsUnlockAndExcludes(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	result := acquireWith(context.Background(), connector, []int64{10}, fixedClock(time.Now()))
	if result.Outcome != AcquireAcquired {
		t.Fatalf("result=%+v", result)
	}

	result.Guard.inner.budget.remaining = 0
	queriesBefore := conn.queryCalls
	var closeCtxErr error
	conn.onClose = func(ctx context.Context) { closeCtxErr = ctx.Err() }

	report := result.Guard.Release()
	if report.OK || !report.BudgetExhausted || !report.Excluded {
		t.Fatalf("Release = %+v", report)
	}
	if report.Reason != ReasonAdvisoryCleanupBudgetExhausted {
		t.Fatalf("Reason=%q, ожидалась причина исчерпания бюджета", report.Reason)
	}
	if !errors.Is(report.Err(), ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, потерян ErrCleanupBudgetExhausted", report.Err())
	}
	if conn.queryCalls != queriesBefore {
		t.Fatalf("после исчерпания отправлены SQL: было %d, стало %d", queriesBefore, conn.queryCalls)
	}
	if conn.releaseCalls != 0 || conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("release=%d hijack=%d close=%d", conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
	}
	if !errors.Is(closeCtxErr, context.DeadlineExceeded) {
		t.Fatalf("Close context err=%v, ожидался истёкший контекст", closeCtxErr)
	}
	if !errors.Is(report.CloseError, context.DeadlineExceeded) ||
		report.CloseReason != ReasonAdvisoryConnectionCloseFailed {
		t.Fatalf("CloseError=%v CloseReason=%q, причина Close потеряна", report.CloseError, report.CloseReason)
	}
}

func TestGuardZeroValueAndNilPointerAreSafe(t *testing.T) {
	var zero Guard
	report := zero.Release()
	if report.OK || !errors.Is(report.UnlockError, ErrGuardNotInitialized) {
		t.Fatalf("zero Release = %+v", report)
	}
	var nilGuard *Guard
	report = nilGuard.Release()
	if report.OK || !errors.Is(report.UnlockError, ErrGuardNotInitialized) {
		t.Fatalf("nil Release = %+v", report)
	}
	report = (&Guard{}).Release()
	if report.OK || !errors.Is(report.UnlockError, ErrGuardNotInitialized) {
		t.Fatalf("empty Release = %+v", report)
	}
}

func TestGuardInternalOwnedWithoutConnectionDoesNotFalseSucceed(t *testing.T) {
	g := &Guard{inner: &guard{state: stateOwned}}
	report := g.Release()
	if report.OK || !errors.Is(report.UnlockError, ErrGuardNotInitialized) {
		t.Fatalf("Release = %+v", report)
	}
}

func TestGuardCopiesShareSingleOwnership(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{10, 20}).Guard

	copyGuard := *g
	first := copyGuard.Release()
	if !first.OK {
		t.Fatalf("Release копии = %+v", first)
	}
	second := g.Release()
	if !second.OK {
		t.Fatalf("Release оригинала = %+v", second)
	}
	if len(conn.unlockKeys) != 2 || conn.releaseCalls != 1 {
		t.Fatalf("unlock=%v release=%d, копия создала второе владение", conn.unlockKeys, conn.releaseCalls)
	}
}

func TestGuardExcludeThenReleaseDoesNotUnlockOrRelease(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{19}).Guard

	first := g.inner.exclude()
	second := g.inner.exclude()
	if first.Err != nil || second.Err != nil {
		t.Fatalf("CloseReport = %v / %v", first, second)
	}
	if conn.hijackCalls != 1 || conn.closeCalls != 1 {
		t.Fatalf("hijack=%d close=%d, повторное исключение запрещено", conn.hijackCalls, conn.closeCalls)
	}
	if g.inner.state != stateExcluded {
		t.Fatalf("state = %v, ожидалось excluded", g.inner.state)
	}
	report := g.Release()
	if report.OK || !report.Excluded {
		t.Fatalf("Release после Exclude = %+v", report)
	}
	if conn.releaseCalls != 0 || len(conn.unlockKeys) != 0 {
		t.Fatalf("Release после Exclude вернул соединение или отправил SQL: release=%d unlock=%v",
			conn.releaseCalls, conn.unlockKeys)
	}
}

func TestGuardReleaseThenExcludeDoesNotHijack(t *testing.T) {
	conn := &fakeDedicatedConn{id: "A"}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}
	g := mustAcquire(t, connector, []int64{23}).Guard

	report := g.Release()
	if !report.OK {
		t.Fatalf("Release = %+v", report)
	}
	second := g.Release()
	if !second.OK {
		t.Fatalf("повторный Release = %+v", second)
	}
	if conn.releaseCalls != 1 {
		t.Fatalf("release=%d, повторный Release должен быть no-op", conn.releaseCalls)
	}
	if g.inner.state != stateReleased {
		t.Fatalf("state = %v, ожидалось released", g.inner.state)
	}
	closeReport := g.inner.exclude()
	if closeReport.Err != nil {
		t.Fatalf("CloseReport = %v, ожидался no-op", closeReport.Err)
	}
	if conn.hijackCalls != 0 || conn.closeCalls != 0 {
		t.Fatalf("hijack=%d close=%d после Release", conn.hijackCalls, conn.closeCalls)
	}
}

func TestReleaseReportErrPreservesBothCauses(t *testing.T) {
	unlockErr := errors.New("unlock failed")
	closeErr := errors.New("close failed")
	report := ReleaseReport{UnlockError: unlockErr, CloseError: closeErr}
	err := report.Err()
	if !errors.Is(err, ErrUnlockFailed) || !errors.Is(err, unlockErr) {
		t.Fatalf("Err()=%v, потеряна причина unlock", err)
	}
	if !errors.Is(err, ErrCloseFailed) || !errors.Is(err, closeErr) {
		t.Fatalf("Err()=%v, потеряна причина Close", err)
	}
}
