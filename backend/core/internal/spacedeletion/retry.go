package spacedeletion

import (
	"context"
	"log/slog"
	"time"
)

const (
	retryDelayFirst  = 15 * time.Second
	retryDelaySecond = 30 * time.Second
	retryDelayThird  = 60 * time.Second
	maxRetryAttempts = 3
)

// retryDelay возвращает задержку перед попыткой 1..3; 0 — повтор запрещён.
func retryDelay(attempt int) time.Duration {
	switch attempt {
	case 1:
		return retryDelayFirst
	case 2:
		return retryDelaySecond
	case 3:
		return retryDelayThird
	default:
		return 0
	}
}

// retryBudget хранит израсходованные ускоренные попытки эпизода. used растёт
// при начале попытки, а не при взведении таймера.
type retryBudget struct {
	used      int
	exhausted bool
}

func (b *retryBudget) reset() {
	*b = retryBudget{}
}

func (b *retryBudget) canSchedule() bool {
	return !b.exhausted && b.used < maxRetryAttempts
}

// beginAttempt расходует единицу бюджета в момент начала ускоренной попытки.
// Вызывается только для события Retry в состоянии Backoff, где canSchedule
// уже проверен при взведении таймера.
func (b *retryBudget) beginAttempt() int {
	b.used++
	return b.used
}

// beginRetryAttempt — последняя граница перед расходом бюджета: отмена,
// обнаруженная после подготовки прохода, не начинает ускоренную попытку.
// Возвращает false, если контекст уже завершён.
func (b *retryBudget) beginRetryAttempt(ctx context.Context) (int, bool) {
	if ctx.Err() != nil {
		return 0, false
	}
	return b.beginAttempt(), true
}

// cleanPass — единственное основание сбросить бюджет (design §5.8).
func cleanPass(result PassResult) bool {
	if result.CleanupFailed {
		return false
	}
	return result.Outcome == OutcomeNoWork || result.Outcome == OutcomeSucceeded
}

// runTimers — тестовая граница времени цикла Run: production использует один
// time.Timer и один time.Ticker, тесты — управляемые каналы без ожидания секунд.
type runTimers interface {
	tick() <-chan time.Time
	retry() <-chan time.Time
	armRetry(time.Duration)
	stopRetry()
	stop()
}

type realRunTimers struct {
	ticker *time.Ticker
	timer  *time.Timer
	armed  bool
}

func newRealRunTimers(interval time.Duration) *realRunTimers {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	return &realRunTimers{ticker: time.NewTicker(interval), timer: timer}
}

func (t *realRunTimers) tick() <-chan time.Time { return t.ticker.C }

func (t *realRunTimers) retry() <-chan time.Time {
	if !t.armed {
		return nil
	}
	return t.timer.C
}

func (t *realRunTimers) armRetry(delay time.Duration) {
	t.timer.Stop()
	t.timer.Reset(delay)
	t.armed = true
}

func (t *realRunTimers) stopRetry() {
	if !t.armed {
		return
	}
	t.timer.Stop()
	t.armed = false
}

func (t *realRunTimers) stop() {
	t.stopRetry()
	t.ticker.Stop()
}

type runPassFunc func(context.Context, Trigger, int) PassResult

// runState — состояния цикла Run, которые нужно хранить между итерациями
// (design §8.1). Running не хранится: проход синхронный, и цикл не может
// находиться в нём между итерациями.
type runState int

const (
	runStateIdle runState = iota
	runStateBackoff
	runStateExhausted
	runStateStopped
)

// runEvent — нормализованное событие цикла с приоритетом
// ctx.Done > retry > tick > wake (design §8.2).
type runEvent int

const (
	runEventStartup runEvent = iota
	runEventRetry
	runEventTick
	runEventWake
)

// runTransition — чистое решение по результату прохода: бюджет и таймеры
// меняет runLoop, поэтому матрицу design §8.1 можно проверять таблично.
type runTransition struct {
	next         runState
	resetBudget  bool
	armRetry     bool
	attempt      int
	delay        time.Duration
	exhausted    bool
	logExhausted bool
}

// decideRunTransition применяет правила design §8.1–§8.2 к результату прохода.
func decideRunTransition(budget retryBudget, result PassResult) runTransition {
	if result.Outcome == OutcomeCancelled {
		return runTransition{next: runStateStopped}
	}
	if cleanPass(result) {
		return runTransition{next: runStateIdle, resetBudget: true}
	}
	if !result.Retryable() {
		// Бюджет исчерпан, но событие исчерпания не пишется.
		return runTransition{next: runStateExhausted, exhausted: true}
	}
	if budget.canSchedule() {
		attempt := budget.used + 1
		return runTransition{
			next:     runStateBackoff,
			armRetry: true,
			attempt:  attempt,
			delay:    retryDelay(attempt),
		}
	}
	// Событие исчерпания пишется только при первом переходе в Exhausted:
	// повторные неудачные проходы бюджет не пополняют и журнал не дублируют.
	return runTransition{
		next: runStateExhausted, exhausted: true, logExhausted: !budget.exhausted,
	}
}

// runLoop — единственный цикл: старт, тик, сигнал и повтор в одной горутине.
// Перед проходом готовые события сворачиваются по приоритету
// ctx.Done > retry > tick > wake, поэтому случайный select не меняет число
// проходов, расход бюджета и исход.
func (s *Service) runLoop(ctx context.Context, logger *slog.Logger,
	timers runTimers, pass runPassFunc,
) {
	// Один defer на выход: сначала останавливаются таймеры, затем пишется
	// событие остановки. Раздельные defer давали обратный порядок — запись
	// выполнялась, пока тикер ещё работал (design §8.3).
	defer func() {
		timers.stop()
		logPurgeSchedulerStopped(logger)
	}()

	budget := retryBudget{}
	state := runStateIdle
	event := runEventStartup

	for {
		if ctx.Err() != nil {
			return
		}

		var trigger Trigger
		switch event {
		case runEventStartup:
			trigger = TriggerStartup
		case runEventTick:
			trigger = TriggerTick
		case runEventWake:
			trigger = TriggerWake
		case runEventRetry:
			trigger = TriggerRetry
		}

		// Running (design §8.1): проход синхронный, поэтому отдельного
		// состояния в переменной нет; таймер снят, готовые тик и сигнал
		// сворачиваются в этот проход. Сигнал, пришедший уже во время прохода,
		// проверяется после него: при чистом исходе он даёт дополнительный
		// проход, при отказе поглощается (см. ниже).
		timers.stopRetry()
		drainTicks(timers.tick())
		drainWake(s.wake)

		// Отмена могла прийти после выбора события и во время подготовки
		// прохода. Для Retry проверка встроена в расход бюджета: попытка не
		// начинается, если контекст уже завершён. Для остальных событий
		// отмена после подготовки не запускает проход. Отмена после этой
		// проверки классифицируется самим проходом как cancelled (design §8.2).
		attempt := 0
		if event == runEventRetry {
			var ok bool
			if attempt, ok = budget.beginRetryAttempt(ctx); !ok {
				return
			}
		} else if ctx.Err() != nil {
			return
		}

		result := pass(ctx, trigger, attempt)

		// Running + Tick: тик во время прохода не создаёт второй проход.
		drainTicks(timers.tick())

		if ctx.Err() != nil {
			return
		}

		// Running + Wake: дополнительный обычный проход выполняется только
		// после чистого прохода. При повторяемом отказе сигнал не обходит
		// backoff: он поглощается, а запланированный Retry или штатный Tick
		// видит все purging-строки (design §7.4, задача 4.5). Иначе поток
		// сигналов давал бы неограниченную цепочку Attempt=0 и откладывал Retry.
		pendingWake := wakeReadyNow(s.wake)

		decision := decideRunTransition(budget, result)
		if decision.resetBudget {
			budget.reset()
		}
		if decision.exhausted {
			if decision.logExhausted {
				logPurgeRetryExhausted(logger, budget.used, result)
			}
			budget.exhausted = true
		}
		if decision.next == runStateStopped {
			return
		}
		state = decision.next

		// Дополнительный проход после сигнала выполняется до взведения повтора
		// и только для чистого результата: ускоренная попытка не расходуется и
		// не журналируется дважды, а backoff не обходится.
		if pendingWake && decision.resetBudget {
			event = runEventWake
			continue
		}
		if decision.armRetry {
			timers.armRetry(decision.delay)
			// Событие пишется после фактического взведения таймера.
			logPurgeRetryScheduled(logger, decision.attempt, decision.delay, result)
		}

		next, ok := s.waitRunEvent(ctx, timers, state)
		if !ok {
			return
		}
		event = next
	}
}

// waitRunEvent нормализует одновременно готовые каналы в одно событие. Флаги
// готовности сохраняются между итерациями, поэтому выбранная ветка select не
// решает приоритет: ctx.Done > retry > tick > wake. В Backoff сигнал
// поглощается, тик снимает таймер и даёт обычный проход.
func (s *Service) waitRunEvent(ctx context.Context, timers runTimers,
	state runState,
) (runEvent, bool) {
	var retryReady, tickReady, wakeReady bool

	for {
		if ctx.Err() != nil {
			return 0, false
		}

		retryC, tickC := timers.retry(), timers.tick()
		if !retryReady {
			retryReady = timeReady(retryC)
		}
		if !tickReady {
			tickReady = timeReady(tickC)
		}
		if !wakeReady {
			wakeReady = wakeReadyNow(s.wake)
		}

		switch {
		case retryReady && state == runStateBackoff:
			// Готовые тик и сигнал сворачиваются в проход повтора.
			drainTicks(tickC)
			drainWake(s.wake)
			timers.stopRetry()
			return runEventRetry, true
		case tickReady:
			// Повтор имеет приоритет, даже если сработал между опросом и тиком.
			if state == runStateBackoff && timeReady(retryC) {
				retryReady = true
				continue
			}
			timers.stopRetry()
			drainTicks(tickC)
			drainWake(s.wake)
			return runEventTick, true
		case wakeReady:
			wakeReady = false
			if state == runStateBackoff {
				// Backoff + Wake не ускоряет повтор (design §8.2).
				continue
			}
			return runEventWake, true
		}

		select {
		case <-ctx.Done():
			return 0, false
		case <-retryC:
			retryReady = true
		case <-tickC:
			tickReady = true
		case <-s.wake:
			wakeReady = true
		}
	}
}

func timeReady(ch <-chan time.Time) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func wakeReadyNow(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func drainTicks(ch <-chan time.Time) {
	for ch != nil && timeReady(ch) {
	}
}

// drainWake опустошает канал сигнала. Ёмкость канала равна 1, поэтому одного
// неблокирующего чтения достаточно: дополнительные сигналы коалесцируются и
// отбрасываются отправляющей стороной. Повторные чтения не нужны и при
// непрерывной отправке могли бы затянуть подготовку прохода.
func drainWake(ch chan struct{}) {
	select {
	case <-ch:
	default:
	}
}
