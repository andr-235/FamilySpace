//go:build integration

package pgadvisory

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestGuardIntegrationExcludeOwnedConnection доказывает, что внутренний путь
// исключения (Hijack → Close на отдельном cleanup-контексте) изымает
// физическое соединение из пула, завершает серверную сессию и не выдаёт
// исключённое соединение повторно.
func TestGuardIntegrationExcludeOwnedConnection(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	keys := []int64{testKey(t), testKey(t)}

	result := acquireForTest(t, pool, keys...)
	pid := guardPID(t, result.Guard)
	for _, key := range keys {
		requireLockOnPID(t, observer, pid, key)
	}

	report := result.Guard.inner.exclude()
	if report.Err != nil || report.Reason != "" {
		t.Fatalf("exclude = %+v, ожидалось подтверждённое закрытие", report)
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("pool acquired=%d после исключения", acquired)
	}

	// Терминальное состояние: повторный exclude и Release не выполняют
	// повторный Hijack/Close и не отправляют SQL на закрытое соединение.
	second := result.Guard.inner.exclude()
	if second.Err != nil || second.Reason != "" {
		t.Fatalf("повторный exclude = %+v", second)
	}
	released := result.Guard.Release()
	if released.OK || !released.Excluded || released.UnlockError != nil || released.CloseError != nil {
		t.Fatalf("Release после исключения = %+v", released)
	}

	waitSessionGone(t, observer, pid)
	for _, key := range keys {
		waitLockGoneForPID(t, observer, pid, key)
	}
	requireKeysAvailable(t, observer, keys)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение пула после исключения")
	}
	replacementPID := backendPID(t, conn)
	conn.Release()
	if replacementPID == pid {
		t.Fatalf("пул повторно выдал исключённый pid=%d", pid)
	}
	stats := pool.Stat()
	if stats.AcquiredConns() != 0 || stats.TotalConns() > 1 {
		t.Fatalf("pool после замены: acquired=%d total=%d", stats.AcquiredConns(), stats.TotalConns())
	}
	t.Logf("postgres: pid=%d исключён, сессия завершена, замена pid=%d", pid, replacementPID)
}

// TestGuardIntegrationExhaustedBudgetClosesLocalTransport доказывает, что при
// исчерпанном cleanup-бюджете новые unlock не отправляются, соединение
// изымается из пула, а локальный сокет реально закрывается даже с уже
// истёкшим контекстом Close. Немедленное серверное освобождение при сетевой
// неопределённости не заявляется: сессия завершается по закрытому сокету.
func TestGuardIntegrationExhaustedBudgetClosesLocalTransport(t *testing.T) {
	dsn := integrationDSN(t)
	dialer := &faultDialer{faults: []faultConfig{{}}}
	pool := integrationPoolWithDialer(t, dsn, 1, dialer)
	observer := observerConn(t, dsn)
	keys := []int64{testKey(t), testKey(t)}

	result := acquireForTest(t, pool, keys...)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v", result.Outcome, result.Err)
	}
	pid := guardPID(t, result.Guard)
	raw := dialer.conn(t, 0)

	// Защитная граница: остаток принудительно обнулён. Публичный путь с двумя
	// ключами такого состояния не достигает, поведение всё равно определено.
	result.Guard.inner.budget.remaining = 0

	report := result.Guard.Release()
	if report.OK || !report.BudgetExhausted || !report.Excluded {
		t.Fatalf("Release=%+v, ожидалось исчерпание бюджета и исключение", report)
	}
	if report.Reason != ReasonAdvisoryCleanupBudgetExhausted {
		t.Fatalf("Reason=%q", report.Reason)
	}
	if !errors.Is(report.Err(), ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, потерян ErrCleanupBudgetExhausted", report.Err())
	}
	if raw.closeCalls.Load() == 0 {
		t.Fatal("net.Conn.Close не вызван: локальный транспорт не закрыт")
	}
	if err := raw.underlying().SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("локальный сокет не закрыт: SetDeadline err=%v, ожидалось net.ErrClosed", err)
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("pool acquired=%d после исчерпания бюджета", acquired)
	}

	waitSessionGone(t, observer, pid)
	for _, key := range keys {
		waitLockGoneForPID(t, observer, pid, key)
	}
	requireKeysAvailable(t, observer, keys)
}

// delayingUnlockConn задерживает возврат из Scan первого подтверждённого
// unlock, моделируя фактическую задержку транспорта или планировщика. SQL,
// production-константы и способ закрытия соединения не изменяются.
type delayingUnlockConn struct {
	dedicatedConn
	delay      time.Duration
	unlockSQLs atomic.Int32
	delayOnce  sync.Once
}

func (c *delayingUnlockConn) queryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := c.dedicatedConn.queryRow(ctx, sql, args...)
	if sql != unlockLockSQL {
		return row
	}
	c.unlockSQLs.Add(1)
	return delayingRow{Row: row, once: &c.delayOnce, delay: c.delay}
}

type delayingRow struct {
	pgx.Row
	once  *sync.Once
	delay time.Duration
}

func (r delayingRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if err == nil {
		r.once.Do(func() { time.Sleep(r.delay) })
	}
	return err
}

// TestGuardIntegrationTerminalDeadlineExpiryClosesLocalTransport доказывает
// реальное истечение терминального дедлайна на production-транспорте: остаток
// положителен, первый unlock подтверждён, задержка больше остатка приводит к
// пропуску второго unlock, исключению соединения и фактическому закрытию
// локального сокета. Немедленное серверное освобождение при сетевой
// неопределённости не заявляется.
func TestGuardIntegrationTerminalDeadlineExpiryClosesLocalTransport(t *testing.T) {
	dsn := integrationDSN(t)
	dialer := &faultDialer{faults: []faultConfig{{}}}
	pool := integrationPoolWithDialer(t, dsn, 1, dialer)
	observer := observerConn(t, dsn)
	keys := []int64{testKey(t), testKey(t)}

	result := acquireForTest(t, pool, keys...)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v", result.Outcome, result.Err)
	}
	pid := guardPID(t, result.Guard)
	raw := dialer.conn(t, 0)

	delayed := &delayingUnlockConn{
		dedicatedConn: result.Guard.inner.conn,
		delay:         1600 * time.Millisecond,
	}
	result.Guard.inner.conn = delayed
	result.Guard.inner.budget.remaining = 1500 * time.Millisecond

	report := result.Guard.Release()
	if report.OK || !report.BudgetExhausted || !report.Excluded {
		t.Fatalf("Release=%+v, ожидалось реальное исчерпание дедлайна", report)
	}
	if report.Reason != ReasonAdvisoryCleanupBudgetExhausted {
		t.Fatalf("Reason=%q", report.Reason)
	}
	if !errors.Is(report.Err(), ErrCleanupBudgetExhausted) {
		t.Fatalf("Err()=%v, потерян ErrCleanupBudgetExhausted", report.Err())
	}
	if got := delayed.unlockSQLs.Load(); got != 1 {
		t.Fatalf("unlock SQL=%d, второй unlock после дедлайна запрещён", got)
	}
	if raw.closeCalls.Load() == 0 {
		t.Fatal("net.Conn.Close не вызван: локальный транспорт не закрыт")
	}
	if err := raw.underlying().SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("локальный сокет не закрыт: SetDeadline err=%v, ожидалось net.ErrClosed", err)
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("pool acquired=%d после исчерпания дедлайна", acquired)
	}

	// K2: тот же пул должен выдать новое соединение, а не вернуть исключённое.
	// Проверяются отличие PID, работоспособность нового соединения и отсутствие
	// утечки после его возврата в пул.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("не удалось получить соединение из пула после исключения: %v", err)
	}
	replacementPID := backendPID(t, conn)
	var one int
	if err := conn.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		conn.Release()
		t.Fatalf("новое соединение пула неработоспособно: %v", err)
	}
	conn.Release()
	if replacementPID == pid {
		t.Fatalf("пул повторно выдал исключённый pid=%d", pid)
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("pool acquired=%d после возврата нового соединения", acquired)
	}
	t.Logf("исключённый pid=%d, новое соединение pid=%d", pid, replacementPID)

	waitSessionGone(t, observer, pid)
	for _, key := range keys {
		waitLockGoneForPID(t, observer, pid, key)
	}
	requireKeysAvailable(t, observer, keys)
}

type faultConfig struct {
	closeErr error
}

// faultConn — тестовая обёртка реального net.Conn. Она позволяет наблюдать
// вызовы Close, инжектировать ошибку записи Terminate, ошибку закрытия
// транспорта и блокировать запись до сетевого дедлайна, не подменяя pgx.
type faultConn struct {
	net.Conn

	mu         sync.Mutex
	deadline   time.Time
	deadlineCh chan struct{}
	writeErr   error

	blockWrite atomic.Bool
	closeErr   error
	closeCalls atomic.Int32
}

const faultWriteLimit = 5 * time.Second

type faultWriteDeadline struct{}

func (faultWriteDeadline) Error() string   { return "fault conn: write deadline exceeded" }
func (faultWriteDeadline) Timeout() bool   { return true }
func (faultWriteDeadline) Temporary() bool { return true }

func newFaultConn(raw net.Conn, config faultConfig) *faultConn {
	return &faultConn{
		Conn:       raw,
		deadlineCh: make(chan struct{}),
		closeErr:   config.closeErr,
	}
}

// setWriteErr включает ошибку записи только после успешного Acquire: иначе
// стартовый пакет соединения не дошёл бы до PostgreSQL.
func (c *faultConn) setWriteErr(err error) {
	c.mu.Lock()
	c.writeErr = err
	c.mu.Unlock()
}

func (c *faultConn) snapshotDeadline() (time.Time, chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deadline, c.deadlineCh
}

func (c *faultConn) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.deadline = deadline
	previous := c.deadlineCh
	c.deadlineCh = make(chan struct{})
	c.mu.Unlock()
	close(previous)
	return c.Conn.SetDeadline(deadline)
}

// Write реализует управляемую блокировку: при включённом blockWrite операция
// ждёт сетевой дедлайн, который pgx выставляет из cleanup-контекста.
func (c *faultConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	writeErr := c.writeErr
	c.mu.Unlock()
	if writeErr != nil {
		return 0, writeErr
	}
	if !c.blockWrite.Load() {
		return c.Conn.Write(p)
	}
	for {
		deadline, changed := c.snapshotDeadline()
		if deadline.IsZero() {
			select {
			case <-changed:
				continue
			case <-time.After(faultWriteLimit):
				return 0, errors.New("fault conn: write blocked without a deadline")
			}
		}
		wait := time.Until(deadline)
		if wait <= 0 {
			return 0, faultWriteDeadline{}
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
			return 0, faultWriteDeadline{}
		case <-changed:
			timer.Stop()
			continue
		case <-time.After(faultWriteLimit):
			timer.Stop()
			return 0, errors.New("fault conn: write deadline not reached")
		}
	}
}

func (c *faultConn) Close() error {
	c.closeCalls.Add(1)
	err := c.Conn.Close()
	if c.closeErr != nil {
		return c.closeErr
	}
	return err
}

// underlying возвращает реальный транспорт, обёрнутый faultConn. Проверка его
// состояния после Guard cleanup отличает вызов Close от фактического
// освобождения локального файлового дескриптора.
func (c *faultConn) underlying() net.Conn {
	return c.Conn
}

type faultDialer struct {
	mu     sync.Mutex
	conns  []*faultConn
	faults []faultConfig
}

func (d *faultDialer) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	raw, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	index := len(d.conns)
	config := faultConfig{}
	if index < len(d.faults) {
		config = d.faults[index]
	}
	conn := newFaultConn(raw, config)
	d.conns = append(d.conns, conn)
	d.mu.Unlock()
	return conn, nil
}

func (d *faultDialer) conn(t *testing.T, index int) *faultConn {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if index >= len(d.conns) {
		t.Fatalf("диалер создал %d соединений, ожидалось не меньше %d", len(d.conns), index+1)
	}
	return d.conns[index]
}

func integrationPoolWithDialer(t *testing.T, dsn string, maxConns int32, dialer *faultDialer) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("не удалось разобрать строку подключения (значение не выводится)")
	}
	config.MaxConns = maxConns
	config.MinConns = 0
	config.ConnConfig.DialFunc = dialer.Dial
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal("не удалось создать пул (значение строки подключения не выводится)")
	}
	t.Cleanup(pool.Close)
	return pool
}

// TestGuardIntegrationCloseTransportFault проходит через production-адаптер
// poolConn.hijack и реальный pgx Close: подменяется только транспортный
// net.Conn. Проверяются ошибка записи Terminate, блокирующая запись до
// дедлайна и ошибка закрытия самого транспорта.
func TestGuardIntegrationCloseTransportFault(t *testing.T) {
	terminateErr := errors.New("injected terminate write failure")
	transportCloseErr := errors.New("injected transport close failure")

	tests := []struct {
		name         string
		writeErr     error
		closeErr     error
		blockWrite   bool
		wantCloseErr error
	}{
		{name: "ошибка записи Terminate", writeErr: terminateErr},
		{name: "блокирующая запись до дедлайна", blockWrite: true},
		{name: "ошибка закрытия транспорта", closeErr: transportCloseErr, wantCloseErr: transportCloseErr},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dsn := integrationDSN(t)
			dialer := &faultDialer{faults: []faultConfig{{closeErr: test.closeErr}}}
			pool := integrationPoolWithDialer(t, dsn, 1, dialer)
			observer := observerConn(t, dsn)
			keys := []int64{testKey(t), testKey(t)}

			result := acquireForTest(t, pool, keys...)
			if result.Outcome != AcquireAcquired || result.Guard == nil {
				t.Fatalf("outcome=%v err=%v", result.Outcome, result.Err)
			}
			pid := guardPID(t, result.Guard)
			raw := dialer.conn(t, 0)
			if test.writeErr != nil {
				raw.setWriteErr(test.writeErr)
			}
			if test.blockWrite {
				raw.blockWrite.Store(true)
			}

			started := time.Now()
			report := result.Guard.inner.exclude()
			elapsed := time.Since(started)
			if elapsed > 3*time.Second {
				t.Fatalf("exclude выполнялся %s, ожидалось ограничение cleanup-бюджетом", elapsed)
			}
			if test.blockWrite && elapsed < 500*time.Millisecond {
				t.Fatalf("блокирующая запись завершилась за %s: дедлайн не применялся", elapsed)
			}
			if raw.closeCalls.Load() == 0 {
				t.Fatal("net.Conn.Close не вызван: локальный транспорт не закрыт")
			}
			if test.wantCloseErr != nil {
				if !errors.Is(report.Err, test.wantCloseErr) ||
					report.Reason != ReasonAdvisoryConnectionCloseFailed {
					t.Fatalf("report = %+v, ожидалась ошибка Close и безопасная категория", report)
				}
			} else if report.Err != nil || report.Reason != "" {
				t.Fatalf("report = %+v, ошибка Terminate не должна скрывать закрытие сокета", report)
			}

			// Повторное исключение и Release не вызывают повторный Close.
			callsBefore := raw.closeCalls.Load()
			second := result.Guard.inner.exclude()
			released := result.Guard.Release()
			if got := raw.closeCalls.Load(); got != callsBefore {
				t.Fatalf("повторный Close транспорта: было %d, стало %d", callsBefore, got)
			}
			if test.wantCloseErr != nil {
				if !errors.Is(second.Err, test.wantCloseErr) ||
					second.Reason != ReasonAdvisoryConnectionCloseFailed {
					t.Fatalf("повторный exclude = %+v", second)
				}
				if !errors.Is(released.CloseError, test.wantCloseErr) ||
					released.CloseReason != ReasonAdvisoryConnectionCloseFailed {
					t.Fatalf("Release = %+v, категория Close потеряна", released)
				}
			} else if second.Err != nil || released.CloseError != nil {
				t.Fatalf("second = %+v, released = %+v", second, released)
			}

			// Фактическое закрытие локального сокета, а не только вызов Close.
			// Закрытый TCP-дескриптор отвергает SetDeadline с net.ErrClosed;
			// EOF, timeout и reset от сервера такого доказательства не дают.
			// SetDeadline не блокируется, поэтому проверка не может зависнуть.
			if err := raw.underlying().SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("локальный сокет не закрыт: SetDeadline err=%v, ожидалось net.ErrClosed", err)
			}

			if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
				t.Fatalf("pool acquired=%d после исключения", acquired)
			}
			waitSessionGone(t, observer, pid)
			for _, key := range keys {
				waitLockGoneForPID(t, observer, pid, key)
			}
			requireKeysAvailable(t, observer, keys)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			conn, err := pool.Acquire(ctx)
			if err != nil {
				t.Fatal("не удалось получить соединение пула после исключения")
			}
			replacementPID := backendPID(t, conn)
			conn.Release()
			if replacementPID == pid {
				t.Fatalf("пул повторно выдал исключённый pid=%d", pid)
			}
			t.Logf("postgres: pid=%d закрыт через %d вызов(а) транспорта, замена pid=%d",
				pid, callsBefore, replacementPID)
		})
	}
}
