package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// fakePool фиксирует факт закрытия и может блокироваться, имитируя зависший
// pgxpool.Close.
type fakePool struct {
	block   <-chan struct{}
	onClose func()

	once   sync.Once
	closed chan struct{}
}

func newFakePool() *fakePool {
	return &fakePool{closed: make(chan struct{})}
}

func (p *fakePool) Close() {
	if p.block != nil {
		<-p.block
	}
	if p.onClose != nil {
		p.onClose()
	}
	p.once.Do(func() { close(p.closed) })
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s не завершилось", what)
	}
}

func TestStopBudgetUsesApprovedLimits(t *testing.T) {
	b := defaultStopBudget()
	if b.wait != 4*time.Second || b.close != time.Second || b.grace != 15*time.Second {
		t.Fatalf("budget=%+v, утверждены 4s/1s/15s", b)
	}
	if internalStopBudget != 15*time.Second {
		t.Fatalf("internalStopBudget=%s, утверждено 15s", internalStopBudget)
	}
	if shutdownTimeout != 10*time.Second {
		t.Fatalf("shutdownTimeout=%s, утверждено 10s", shutdownTimeout)
	}
}

// TestStopSignalRecordsStartBeforeCancellation проверяет D3: момент сигнала
// фиксируется до отмены, поэтому более поздний вызов start() не сдвигает
// начало бюджета даже если наблюдатель проснулся с задержкой.
func TestStopSignalRecordsStartBeforeCancellation(t *testing.T) {
	signalAt := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	current := signalAt
	now := func() time.Time { return current }

	signals := make(chan os.Signal, 1)
	s := startStopSignal(context.Background(), signals, func() {}, now)

	signals <- syscall.SIGTERM
	select {
	case <-s.ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("сигнал не отменил контекст")
	}

	current = signalAt.Add(5 * time.Second)
	if got := s.start(); !got.Equal(signalAt) {
		t.Fatalf("start=%s, ожидался момент сигнала %s", got, signalAt)
	}
	s.stop()
}

// TestStopSignalWithoutSignalUsesCurrentTime проверяет ранний возврат сервера:
// сигнала нет, началом остановки становится текущий момент, а не ноль.
func TestStopSignalWithoutSignalUsesCurrentTime(t *testing.T) {
	started := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	s := startStopSignal(context.Background(), make(chan os.Signal), func() {}, func() time.Time { return started })
	defer s.stop()

	if got := s.start(); !got.Equal(started) {
		t.Fatalf("start=%s, ожидался текущий момент %s", got, started)
	}
}

// TestFinishServeUsesStopStartNotReturnTime проверяет сценарий §9.3.8.7.5 №8 в
// масштабе короткого бюджета: если сигнал пришёл давно и внутренний предел уже
// исчерпан, ожидание и закрытие не получают новые 5 секунд от момента возврата
// сервера.
func TestFinishServeUsesStopStartNotReturnTime(t *testing.T) {
	work := newBackgroundWork()
	backgroundRelease := make(chan struct{})
	work.goRun(func() { <-backgroundRelease })
	defer close(backgroundRelease)

	pool := newFakePool()
	poolBlock := make(chan struct{})
	pool.block = poolBlock
	defer close(poolBlock)

	var logs bytes.Buffer
	budget := stopBudget{wait: 5 * time.Second, close: 5 * time.Second, grace: 100 * time.Millisecond}
	started := time.Now()
	code := finishServe(nil, work, pool, started.Add(-time.Second), budget, time.Now,
		slog.New(slog.NewJSONHandler(&logs, nil)))
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("остановка не ограничена остатком stopStart: %s", elapsed)
	}
	if code != 0 {
		t.Fatalf("finishServe=%d, ожидался 0", code)
	}
	if !strings.Contains(logs.String(), "background_wait_timeout") {
		t.Fatalf("нет отметки таймаута: %s", logs.String())
	}
}

func TestStopBudgetDeadlines(t *testing.T) {
	b := defaultStopBudget()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	t.Run("обычная остановка", func(t *testing.T) {
		stopStart := now.Add(-time.Second)
		if got, want := b.waitDeadline(now, stopStart), now.Add(4*time.Second); !got.Equal(want) {
			t.Fatalf("waitDeadline=%s, ожидался %s", got, want)
		}
		if got, want := b.closeDeadline(now, stopStart), now.Add(time.Second); !got.Equal(want) {
			t.Fatalf("closeDeadline=%s, ожидался %s", got, want)
		}
	})

	t.Run("Shutdown израсходовал общий срок", func(t *testing.T) {
		stopStart := now.Add(-12 * time.Second)
		if got, want := b.waitDeadline(now, stopStart), stopStart.Add(14*time.Second); !got.Equal(want) {
			t.Fatalf("waitDeadline=%s, ожидался остаток %s", got, want)
		}
		stopStart = now.Add(-20 * time.Second)
		if got, want := b.closeDeadline(now, stopStart), stopStart.Add(15*time.Second); !got.Equal(want) {
			t.Fatalf("closeDeadline=%s, ожидался %s", got, want)
		}
	})
}

// TestBackgroundWorkWaitsAllInParallel отпускает несколько циклов общим
// барьером: последовательное ожидание по сервисам не уложилось бы в один
// короткий бюджет.
func TestBackgroundWorkWaitsAllInParallel(t *testing.T) {
	work := newBackgroundWork()
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(3)
	for range 3 {
		work.goRun(func() {
			started.Done()
			<-release
		})
	}
	started.Wait()

	budget := stopBudget{wait: 2 * time.Second, close: time.Second, grace: 10 * time.Second}
	done := make(chan bool, 1)
	go func() { done <- budget.waitBackgroundTimedOut(work.finished(), time.Now, time.Now()) }()
	close(release)
	if timedOut := <-done; timedOut {
		t.Fatal("общее ожидание истекло при готовых циклах")
	}
	waitClosed(t, work.finished(), "группа фоновых циклов")
}

func TestBackgroundWaitTimesOutOnHungGoroutine(t *testing.T) {
	work := newBackgroundWork()
	release := make(chan struct{})
	work.goRun(func() { <-release })
	defer close(release)

	budget := stopBudget{wait: 30 * time.Millisecond, close: time.Second, grace: 10 * time.Second}
	if !budget.waitBackgroundTimedOut(work.finished(), time.Now, time.Now()) {
		t.Fatal("зависшая горутина не привела к таймауту ожидания")
	}
}

func TestClosePoolIsBounded(t *testing.T) {
	budget := stopBudget{wait: time.Second, close: 30 * time.Millisecond, grace: 10 * time.Second}

	fast := newFakePool()
	if closed := budget.closePool(fast, time.Now, time.Now()); !closed {
		t.Fatal("быстрое закрытие пула не подтверждено")
	}

	blocked := newFakePool()
	block := make(chan struct{})
	blocked.block = block
	started := time.Now()
	if closed := budget.closePool(blocked, time.Now, time.Now()); closed {
		t.Fatal("зависшее закрытие пула объявлено завершённым")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("закрытие пула не ограничено: %s", elapsed)
	}
	close(block)
	waitClosed(t, blocked.closed, "закрытие пула после освобождения")
}

func TestFinishServeWaitsBeforeClosingPool(t *testing.T) {
	work := newBackgroundWork()
	release := make(chan struct{})
	var worked atomic.Bool
	work.goRun(func() {
		<-release
		worked.Store(true)
	})

	pool := newFakePool()
	pool.onClose = func() {
		if !worked.Load() {
			t.Error("пул закрыт до завершения фонового цикла")
		}
	}
	budget := stopBudget{wait: 2 * time.Second, close: time.Second, grace: 10 * time.Second}

	result := make(chan int, 1)
	go func() {
		result <- finishServe(nil, work, pool, time.Now(), budget, time.Now, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	}()
	select {
	case code := <-result:
		t.Fatalf("finishServe вернул %d до завершения цикла", code)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if code := <-result; code != 0 {
		t.Fatalf("finishServe=%d, ожидался 0", code)
	}
	waitClosed(t, pool.closed, "закрытие пула")
}

func TestFinishServeErrorStillWaitsAndCloses(t *testing.T) {
	work := newBackgroundWork()
	release := make(chan struct{})
	var worked atomic.Bool
	work.goRun(func() {
		<-release
		worked.Store(true)
	})
	pool := newFakePool()
	pool.onClose = func() {
		if !worked.Load() {
			t.Error("пул закрыт до ожидания при ошибке Shutdown")
		}
	}

	var logs bytes.Buffer
	budget := stopBudget{wait: 2 * time.Second, close: time.Second, grace: 10 * time.Second}
	result := make(chan int, 1)
	go func() {
		result <- finishServe(errors.New("shutdown failed"), work, pool, time.Now(), budget, time.Now,
			slog.New(slog.NewJSONHandler(&logs, nil)))
	}()
	close(release)

	if code := <-result; code != 1 {
		t.Fatalf("finishServe=%d, ожидался 1", code)
	}
	waitClosed(t, pool.closed, "закрытие пула после ошибки Shutdown")
	if !strings.Contains(logs.String(), "HTTP-сервер завершился с ошибкой") {
		t.Fatal("существующая запись об ошибке HTTP-сервера потеряна")
	}
}

func TestFinishServeTimeoutReportsAndDoesNotBlockExit(t *testing.T) {
	work := newBackgroundWork()
	backgroundRelease := make(chan struct{})
	work.goRun(func() { <-backgroundRelease })

	pool := newFakePool()
	poolBlock := make(chan struct{})
	pool.block = poolBlock

	var logs bytes.Buffer
	budget := stopBudget{wait: 20 * time.Millisecond, close: 20 * time.Millisecond, grace: 10 * time.Second}
	started := time.Now()
	code := finishServe(nil, work, pool, time.Now(), budget, time.Now, slog.New(slog.NewJSONHandler(&logs, nil)))
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("зависшие фон и пул задержали выход на %s", elapsed)
	}
	if code != 0 {
		t.Fatalf("finishServe=%d, ожидался 0", code)
	}

	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(logs.String())), &record); err != nil {
		t.Fatalf("запись об остановке не разобрана: %v", err)
	}
	if record["background_wait_timeout"] != true {
		t.Fatalf("нет background_wait_timeout=true: %s", logs.String())
	}
	for _, forbidden := range []string{"space_id", "account_id", "error", "dsn"} {
		if _, ok := record[forbidden]; ok {
			t.Fatalf("запись об остановке содержит запрещённое поле %q", forbidden)
		}
	}
	close(backgroundRelease)
	close(poolBlock)
	waitClosed(t, pool.closed, "закрытие пула после дедлайна")
}

func TestFinishServeNormalStopHasNoTimeoutFlag(t *testing.T) {
	work := newBackgroundWork()
	work.goRun(func() {})
	pool := newFakePool()

	var logs bytes.Buffer
	budget := stopBudget{wait: time.Second, close: time.Second, grace: 10 * time.Second}
	if code := finishServe(nil, work, pool, time.Now(), budget, time.Now,
		slog.New(slog.NewJSONHandler(&logs, nil))); code != 0 {
		t.Fatalf("finishServe=%d, ожидался 0", code)
	}
	if strings.Contains(logs.String(), "background_wait_timeout") {
		t.Fatalf("поле таймаута появилось без превышения дедлайна: %s", logs.String())
	}
}

func TestRunEveryDoesNotStartAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var passes atomic.Int32
	runEvery(ctx, time.Hour, func() { passes.Add(1) })
	if passes.Load() != 0 {
		t.Fatalf("отменённый контекст запустил %d проходов", passes.Load())
	}
}

func TestRunEveryStopsAfterCancelInPass(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var passes atomic.Int32
	runEvery(ctx, time.Hour, func() {
		passes.Add(1)
		cancel()
	})
	if passes.Load() != 1 {
		t.Fatalf("проходов=%d, ожидался ровно один", passes.Load())
	}
}

func TestRunEveryRunsTicksUntilCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	passes := make(chan struct{}, 10)
	done := make(chan struct{})
	go func() {
		runEvery(ctx, 5*time.Millisecond, func() {
			select {
			case passes <- struct{}{}:
			default:
			}
		})
		close(done)
	}()
	for range 2 {
		select {
		case <-passes:
		case <-time.After(2 * time.Second):
			t.Fatal("проход по интервалу не выполнен")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runEvery не завершился после отмены")
	}
}
