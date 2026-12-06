package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"time"
)

// Пределы завершения из design §9.3.8.7: 4 с на все фоновые циклы, 1 с на
// закрытие пула и внутренний предел остановки 15 с. Контейнерный
// stop_grace_period равен 20 с, поэтому у Docker остаётся резерв 5 с.
const (
	backgroundWaitBudget = 4 * time.Second
	poolCloseBudget      = 1 * time.Second
	internalStopBudget   = 15 * time.Second
)

// stopBudget позволяет тестам заменить утверждённые секунды короткими
// значениями, не меняя production defaults.
type stopBudget struct {
	wait  time.Duration
	close time.Duration
	grace time.Duration
}

func defaultStopBudget() stopBudget {
	return stopBudget{wait: backgroundWaitBudget, close: poolCloseBudget, grace: internalStopBudget}
}

// stopSignal переводит SIGINT/SIGTERM в отмену контекста и фиксирует момент
// сигнала до отмены. Отложенный context.AfterFunc не подходит: его позднее
// выполнение сдвигало бы stopStart и продлевало общий бюджет.
type stopSignal struct {
	ctx     context.Context
	cancel  context.CancelFunc
	notify  <-chan os.Signal
	release func()

	mu    sync.Mutex
	now   func() time.Time
	at    time.Time
	fixed bool
}

// newStopSignal подписывается на сигналы процесса и запускает наблюдатель.
func newStopSignal(parent context.Context, now func() time.Time, signals ...os.Signal) *stopSignal {
	notify := make(chan os.Signal, 1)
	signal.Notify(notify, signals...)
	return startStopSignal(parent, notify, func() { signal.Stop(notify) }, now)
}

// startStopSignal отделён от подписки, чтобы регрессия проверяла порядок
// «зафиксировать момент → отменить контекст» на управляемом канале.
func startStopSignal(parent context.Context, notify <-chan os.Signal, release func(), now func() time.Time) *stopSignal {
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(parent)
	s := &stopSignal{
		ctx:     ctx,
		cancel:  cancel,
		notify:  notify,
		release: release,
		now:     now,
	}
	go s.watch()
	return s
}

func (s *stopSignal) watch() {
	select {
	case <-s.notify:
		s.markNow()
		s.cancel()
	case <-s.ctx.Done():
	}
}

func (s *stopSignal) markNow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.fixed {
		s.at = s.now()
		s.fixed = true
	}
}

// start возвращает зафиксированный момент сигнала, а при его отсутствии —
// текущий момент (ранний возврат server.Run без остановки).
func (s *stopSignal) start() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fixed {
		return s.at
	}
	return s.now()
}

// stop идемпотентен: повторный вызов безопасен и не меняет зафиксированное
// начало остановки.
func (s *stopSignal) stop() {
	if s.release != nil {
		s.release()
	}
	s.cancel()
}

// waitDeadline = min(now + 4 с, stopStart + 14 с): вторая граница не даёт
// ожиданию выйти за внутренний предел 15 с, оставляя 1 с на закрытие пула.
func (b stopBudget) waitDeadline(now, stopStart time.Time) time.Time {
	deadline := now.Add(b.wait)
	if limit := stopStart.Add(b.grace - b.close); limit.Before(deadline) {
		deadline = limit
	}
	return deadline
}

// closeDeadline = min(now + 1 с, stopStart + 15 с).
func (b stopBudget) closeDeadline(now, stopStart time.Time) time.Time {
	deadline := now.Add(b.close)
	if limit := stopStart.Add(b.grace); limit.Before(deadline) {
		deadline = limit
	}
	return deadline
}

// backgroundWork — одно общее ожидание пяти фоновых циклов runServe.
type backgroundWork struct {
	wg   sync.WaitGroup
	done chan struct{}
	once sync.Once
}

func newBackgroundWork() *backgroundWork {
	return &backgroundWork{done: make(chan struct{})}
}

func (b *backgroundWork) goRun(run func()) {
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		run()
	}()
}

// finished закрывает done после возврата всех циклов, поэтому ожидание
// параллельное, а не последовательное по сервисам.
func (b *backgroundWork) finished() <-chan struct{} {
	b.once.Do(func() {
		go func() {
			b.wg.Wait()
			close(b.done)
		}()
	})
	return b.done
}

// waitDone сообщает, закрылся ли done до дедлайна. Истёкший остаток не создаёт
// таймер, а повторная проверка закрывает гонку с фактическим завершением.
func waitDone(done <-chan struct{}, deadline time.Time, now func() time.Time) bool {
	remaining := deadline.Sub(now())
	if remaining <= 0 {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}

	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
}

func (b stopBudget) waitBackgroundTimedOut(done <-chan struct{}, now func() time.Time, stopStart time.Time) bool {
	return !waitDone(done, b.waitDeadline(now(), stopStart), now)
}

// poolCloser — *database.DB и тестовая подстановка.
type poolCloser interface {
	Close()
}

// closePool не позволяет pgxpool.Close заблокировать выход после bounded wait:
// не дождались закрытия — процесс всё равно завершается.
func (b stopBudget) closePool(pool poolCloser, now func() time.Time, stopStart time.Time) bool {
	closed := make(chan struct{})
	go func() {
		pool.Close()
		close(closed)
	}()
	return waitDone(closed, b.closeDeadline(now(), stopStart), now)
}

// finishServe ждёт фоновые циклы, закрывает пул и пишет запись об остановке.
// При ошибке Shutdown ожидание и закрытие выполняются до возврата кода 1.
func finishServe(serveErr error, work *backgroundWork, pool poolCloser, stopStart time.Time,
	budget stopBudget, now func() time.Time, logger *slog.Logger,
) int {
	timedOut := budget.waitBackgroundTimedOut(work.finished(), now, stopStart)
	budget.closePool(pool, now, stopStart)

	if logger != nil {
		if serveErr != nil {
			logger.Error("HTTP-сервер завершился с ошибкой", "error", serveErr.Error())
		}
		attrs := []any{"service", serviceName}
		if timedOut {
			// Только факт превышения дедлайна, без идентификаторов и ошибок.
			attrs = append(attrs, "background_wait_timeout", true)
		}
		logger.Info("сервис остановлен", attrs...)
	}
	if serveErr != nil {
		return 1
	}
	return 0
}

// runEvery не начинает новый проход после отмены рабочего контекста, даже если
// тик выбран одновременно с отменой.
func runEvery(ctx context.Context, interval time.Duration, pass func()) {
	if ctx.Err() != nil {
		return
	}
	pass()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			pass()
		}
	}
}
