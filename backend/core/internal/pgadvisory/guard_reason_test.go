package pgadvisory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// TestAcquireResidualCheckErrorSetsStructuredReason фиксирует контракт ошибки
// проверки остатков: она остаётся AcquireFailed с исходной ошибкой, но получает
// структурированную причину advisory_acquire_unknown. Причина не выводится из
// состояния контекста, поэтому настоящая ошибка проверки не теряется при
// отменённом родителе и не путается с отменой до проверки.
func TestAcquireResidualCheckErrorSetsStructuredReason(t *testing.T) {
	t.Parallel()

	checkErr := errors.New("residual check failed")
	closeErr := errors.New("close failed")

	tests := []struct {
		name string
		conn *fakeDedicatedConn
		want error
	}{
		{
			name: "неконтекстная ошибка проверки",
			conn: &fakeDedicatedConn{id: "A", residualErr: checkErr},
			want: checkErr,
		},
		{
			name: "context.Canceled от проверки при живом родителе",
			conn: &fakeDedicatedConn{id: "A", residualErr: context.Canceled},
			want: context.Canceled,
		},
		{
			name: "context.DeadlineExceeded от проверки",
			conn: &fakeDedicatedConn{id: "A", residualErr: context.DeadlineExceeded},
			want: context.DeadlineExceeded,
		},
		{
			name: "ошибка проверки и ошибка Close",
			conn: &fakeDedicatedConn{id: "A", residualErr: checkErr, closeErr: closeErr},
			want: checkErr,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			connector := &fakeConnector{conns: []*fakeDedicatedConn{test.conn}}
			result := acquireWith(context.Background(), connector, []int64{5, 6}, fixedClock(time.Now()))

			if result.Outcome != AcquireFailed {
				t.Fatalf("Outcome = %v, ожидался AcquireFailed", result.Outcome)
			}
			if !errors.Is(result.Err, test.want) {
				t.Fatalf("Err = %v, потеряна причина %v", result.Err, test.want)
			}
			if result.Reason != ReasonAdvisoryAcquireUnknown {
				t.Fatalf("Reason = %q, ожидался %q", result.Reason, ReasonAdvisoryAcquireUnknown)
			}
			if result.Guard != nil {
				t.Fatal("Guard создан без доказательства чистоты соединения")
			}
			if result.Attempts != 1 || connector.acquireCalls != 1 {
				t.Fatalf("Attempts = %d, acquireCalls = %d, повтор после ошибки проверки запрещён",
					result.Attempts, connector.acquireCalls)
			}
			if result.BudgetExhausted {
				t.Fatal("одно исключение не исчерпывает cleanup-бюджет")
			}
			if len(result.CloseReports) != 1 {
				t.Fatalf("CloseReports = %d, ожидался один отчёт", len(result.CloseReports))
			}
			if test.conn.closeErr != nil && !errors.Is(result.CloseReports[0].Err, test.conn.closeErr) {
				t.Fatalf("CloseReport = %v, потеряна ошибка Close", result.CloseReports[0])
			}
			if test.conn.closeErr == nil && result.CloseReports[0].Err != nil {
				t.Fatalf("CloseReport = %v, ожидался успешный Close", result.CloseReports[0])
			}
			if test.conn.hijackCalls != 1 || test.conn.closeCalls != 1 || test.conn.releaseCalls != 0 {
				t.Fatalf("hijack=%d close=%d release=%d, соединение должно быть исключено без возврата в пул",
					test.conn.hijackCalls, test.conn.closeCalls, test.conn.releaseCalls)
			}
			if test.conn.acquireCall != 0 || test.conn.unlockCall != 0 {
				t.Fatalf("acquire=%d unlock=%d, после ошибки проверки команды захвата запрещены",
					test.conn.acquireCall, test.conn.unlockCall)
			}
			if test.conn.releaseCalls != 0 {
				t.Fatal("небезопасное соединение возвращено в пул")
			}
		})
	}
}

// TestAcquireResidualCheckErrorDuringParentCancellation проверяет худший случай:
// проверка остатков вернула context.Canceled, а родитель уже завершён. Ошибка
// проверки остаётся настоящей и структурно помеченной, а не растворяется в
// состоянии контекста.
func TestAcquireResidualCheckErrorDuringParentCancellation(t *testing.T) {
	t.Parallel()

	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()

	conn := &fakeDedicatedConn{
		id: "A",
		handler: func(sql string, _ []any) (fakeRow, bool) {
			if sql == residualLocksSQL {
				cancelParent()
				return fakeRow{err: context.Canceled}, true
			}
			return fakeRow{}, false
		},
	}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

	result := acquireWith(parent, connector, []int64{9}, fixedClock(time.Now()))
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("result = %+v, ожидался AcquireFailed с context.Canceled", result)
	}
	if result.Reason != ReasonAdvisoryAcquireUnknown {
		t.Fatalf("Reason = %q, настоящая ошибка проверки потеряна", result.Reason)
	}
	if len(result.CloseReports) != 1 || conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
		t.Fatalf("reports=%v hijack=%d close=%d release=%d",
			result.CloseReports, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
	}
	if connector.acquireCalls != 1 || result.Attempts != 1 {
		t.Fatalf("acquires=%d attempts=%d, повтор запрещён", connector.acquireCalls, result.Attempts)
	}
}

// TestAcquireCancellationBeforeResidualCheckKeepsEmptyReason фиксирует
// границу, на которой держится исправление D5: отмена родителя до проверки
// остатков оставляет Reason пустым. Успешный Close предварительно исключённого
// соединения сам по себе не является ошибкой управления блокировками.
func TestAcquireCancellationBeforeResidualCheckKeepsEmptyReason(t *testing.T) {
	t.Parallel()

	t.Run("отмена до получения соединения", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		cancelParent()
		connector := &fakeConnector{conns: []*fakeDedicatedConn{{id: "A"}}}

		result := acquireWith(parent, connector, []int64{1}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("result = %+v", result)
		}
		if result.Reason != "" {
			t.Fatalf("Reason = %q, ожидалась пустая причина", result.Reason)
		}
		if result.Attempts != 0 || connector.acquireCalls != 0 {
			t.Fatalf("attempts=%d acquires=%d, новый Acquire после отмены запрещён", result.Attempts, connector.acquireCalls)
		}
		if len(result.CloseReports) != 0 {
			t.Fatalf("CloseReports = %v, ожидался пустой набор", result.CloseReports)
		}
	})

	t.Run("отмена после успешного предварительного исключения", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		defer cancelParent()
		first := &fakeDedicatedConn{
			id:            "A",
			residualCount: 1,
			onClose:       func(context.Context) { cancelParent() },
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{first}}

		result := acquireWith(parent, connector, []int64{1}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("result = %+v", result)
		}
		if result.Reason != "" {
			t.Fatalf("Reason = %q, успешный Close не является ошибкой проверки", result.Reason)
		}
		if result.Attempts != 1 || connector.acquireCalls != 1 {
			t.Fatalf("attempts=%d acquires=%d, новая попытка после отмены запрещена", result.Attempts, connector.acquireCalls)
		}
		if len(result.CloseReports) != 1 || result.CloseReports[0].Err != nil {
			t.Fatalf("CloseReports = %v, ожидался один успешный Close", result.CloseReports)
		}
		if first.releaseCalls != 0 || first.hijackCalls != 1 || first.closeCalls != 1 {
			t.Fatalf("release=%d hijack=%d close=%d", first.releaseCalls, first.hijackCalls, first.closeCalls)
		}
	})

	t.Run("отмена после неуспешного предварительного Close", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		defer cancelParent()
		closeErr := errors.New("close failed")
		first := &fakeDedicatedConn{
			id:            "A",
			residualCount: 1,
			closeErr:      closeErr,
			onClose:       func(context.Context) { cancelParent() },
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{first}}

		result := acquireWith(parent, connector, []int64{1}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("result = %+v", result)
		}
		if result.Reason != "" {
			t.Fatalf("Reason = %q, ошибка Close не является ошибкой проверки", result.Reason)
		}
		if len(result.CloseReports) != 1 || !errors.Is(result.CloseReports[0].Err, closeErr) {
			t.Fatalf("CloseReports = %v, ошибка Close потеряна", result.CloseReports)
		}
	})

	t.Run("отмена после второго чистого соединения", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		defer cancelParent()
		conn := &fakeDedicatedConn{
			id: "A",
			onQuery: func(sql string, _ []any) {
				if sql == residualLocksSQL {
					cancelParent()
				}
			},
		}
		connector := &fakeConnector{conns: []*fakeDedicatedConn{conn}}

		result := acquireWith(parent, connector, []int64{1}, fixedClock(time.Now()))
		if result.Outcome != AcquireFailed || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("result = %+v", result)
		}
		if result.Reason != "" {
			t.Fatalf("Reason = %q, ожидалась пустая причина", result.Reason)
		}
		if result.Attempts != 1 || len(result.CloseReports) != 0 {
			t.Fatalf("attempts=%d reports=%v, чистое соединение не исключается", result.Attempts, result.CloseReports)
		}
		if conn.releaseCalls != 1 || conn.hijackCalls != 0 || conn.closeCalls != 0 {
			t.Fatalf("release=%d hijack=%d close=%d, чистое соединение возвращается в пул",
				conn.releaseCalls, conn.hijackCalls, conn.closeCalls)
		}
	})
}

// TestAcquirePoolErrorAfterExclusionKeepsPostgresUnavailable фиксирует, что
// отказ пула не получает признак ошибки проверки остатков: адаптер не должен
// создавать cleanup-отчёт из успешного предварительного Close.
func TestAcquirePoolErrorAfterExclusionKeepsPostgresUnavailable(t *testing.T) {
	t.Parallel()

	closeErr := errors.New("close failed")
	poolErr := errors.New("pool unavailable")

	tests := []struct {
		name     string
		closeErr error
	}{
		{name: "успешный предварительный Close"},
		{name: "неуспешный предварительный Close", closeErr: closeErr},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			first := &fakeDedicatedConn{id: "A", residualCount: 1, closeErr: test.closeErr}
			connector := &fakeConnector{
				conns: []*fakeDedicatedConn{first},
				errs:  []error{nil, poolErr},
			}
			result := acquireWith(context.Background(), connector, []int64{1}, fixedClock(time.Now()))

			if result.Outcome != AcquireFailed || !errors.Is(result.Err, poolErr) {
				t.Fatalf("result = %+v", result)
			}
			if result.Reason != ReasonPostgresUnavailable {
				t.Fatalf("Reason = %q, ожидался %q", result.Reason, ReasonPostgresUnavailable)
			}
			if result.Attempts != 2 || connector.acquireCalls != 2 {
				t.Fatalf("attempts=%d acquires=%d", result.Attempts, connector.acquireCalls)
			}
			if len(result.CloseReports) != 1 {
				t.Fatalf("CloseReports = %v", result.CloseReports)
			}
			if test.closeErr == nil && result.CloseReports[0].Err != nil {
				t.Fatalf("CloseReport = %v, ожидался успешный Close", result.CloseReports[0])
			}
			if first.releaseCalls != 0 {
				t.Fatal("небезопасное соединение возвращено в пул")
			}
		})
	}
}

// TestAcquireTwoExclusionsCannotExhaustCleanupBudget доказывает недостижимость
// D5-17: бюджет исчерпывается только терминальной фазой, а предварительных
// исключений не больше двух по одной секунде из четырёх.
func TestAcquireTwoExclusionsCannotExhaustCleanupBudget(t *testing.T) {
	t.Parallel()

	if cleanupBudgetTimeout <= 2*closeTimeout {
		t.Fatalf("бюджет %s не больше двух исключений по %s: путь исчерпания достижим",
			cleanupBudgetTimeout, closeTimeout)
	}

	first := &fakeDedicatedConn{id: "A", residualCount: 1}
	second := &fakeDedicatedConn{id: "B", residualCount: 1}
	connector := &fakeConnector{conns: []*fakeDedicatedConn{first, second}}

	result := acquireWith(context.Background(), connector, []int64{1}, fixedClock(time.Now()))
	if result.Outcome != AcquireUnknown || result.Guard != nil {
		t.Fatalf("result = %+v, ожидался повторный остаток без Guard", result)
	}
	if result.Attempts != 2 || connector.acquireCalls != 2 {
		t.Fatalf("attempts=%d acquires=%d, третья попытка запрещена", result.Attempts, connector.acquireCalls)
	}
	if result.BudgetExhausted {
		t.Fatal("два предварительных исключения исчерпали четырёхсекундный бюджет")
	}
	if len(result.CloseReports) != 2 {
		t.Fatalf("CloseReports = %d, ожидалось два", len(result.CloseReports))
	}
	for _, conn := range []*fakeDedicatedConn{first, second} {
		if conn.hijackCalls != 1 || conn.closeCalls != 1 || conn.releaseCalls != 0 {
			t.Fatalf("соединение %s: hijack=%d close=%d release=%d",
				conn.id, conn.hijackCalls, conn.closeCalls, conn.releaseCalls)
		}
	}
}

// TestAcquirePoolFailureKeepsPostgresReason фиксирует источник M2: ошибка
// получения соединения из пула получает структурированную причину
// postgres_unavailable даже тогда, когда её цепочка содержит context.Canceled
// или context.DeadlineExceeded. Адаптер обязан использовать эту причину, а не
// классифицировать ошибку только по errors.Is контекста.
func TestAcquirePoolFailureKeepsPostgresReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
	}{
		{
			name: "context.DeadlineExceeded",
			err:  fmt.Errorf("pool acquire: %w", context.DeadlineExceeded),
		},
		{
			name: "context.Canceled",
			err:  fmt.Errorf("pool acquire: %w", context.Canceled),
		},
		{
			name: "обёрнутая ошибка с context.DeadlineExceeded",
			err:  fmt.Errorf("outer: %w", fmt.Errorf("pool acquire: %w", context.DeadlineExceeded)),
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			connector := &fakeConnector{errs: []error{test.err}}
			result := acquireWith(context.Background(), connector, []int64{5}, fixedClock(time.Now()))

			if result.Outcome != AcquireFailed {
				t.Fatalf("Outcome = %v, ожидался AcquireFailed", result.Outcome)
			}
			if !errors.Is(result.Err, test.err) {
				t.Fatalf("Err = %v, потеряна исходная ошибка пула %v", result.Err, test.err)
			}
			if result.Reason != ReasonPostgresUnavailable {
				t.Fatalf("Reason = %q, ожидался %q", result.Reason, ReasonPostgresUnavailable)
			}
			if result.Attempts != 1 || connector.acquireCalls != 1 {
				t.Fatalf("Attempts = %d, acquireCalls = %d, ожидалась одна попытка",
					result.Attempts, connector.acquireCalls)
			}
			if len(result.CloseReports) != 0 {
				t.Fatalf("CloseReports = %v, отказ пула не исключает соединение", result.CloseReports)
			}
			if result.Guard != nil {
				t.Fatal("Guard создан при отказе пула")
			}
		})
	}
}
