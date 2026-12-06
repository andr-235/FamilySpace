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

	// retryExhaustedEvent — событие исчерпания бюджета ускоренных повторов.
	retryExhaustedEvent = "space_purge_retry_exhausted"
	logComponent        = "spacedeletion"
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
func (b *retryBudget) beginAttempt() (int, bool) {
	if !b.canSchedule() {
		return 0, false
	}
	b.used++
	return b.used, true
}

// cleanPass — единственное основание сбросить бюджет (design §5.8).
func cleanPass(result PassResult) bool {
	if result.CleanupFailed {
		return false
	}
	return result.Outcome == OutcomeNoWork || result.Outcome == OutcomeSucceeded
}

// safeRetryReason возвращает закрытую категорию причины без сырого текста ошибки.
func safeRetryReason(result PassResult) string {
	switch result.Outcome {
	case OutcomeSkippedPurgeLock:
		return "purge_lock_busy"
	case OutcomeSkippedReconcileLock:
		return "reconcile_lock_busy"
	case OutcomeTimeout:
		return "pass_timeout"
	case OutcomePartial, OutcomeRetryableFailure:
		if result.CleanupReason != "" {
			return result.CleanupReason
		}
		return "partial_failure"
	default:
		return "partial_failure"
	}
}

func logRetryExhausted(logger *slog.Logger, attempts int, reason string) {
	if logger == nil {
		return
	}
	attrs := []any{
		"event", retryExhaustedEvent,
		"component", logComponent,
		"attempts", attempts,
	}
	if reason != "" {
		attrs = append(attrs, "reason", reason)
	}
	logger.Warn("бюджет ускоренных повторов очистки исчерпан", attrs...)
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

type runTrigger struct {
	trigger Trigger
	attempt int
}

type runPassFunc func(context.Context, Trigger, int) PassResult

// runLoop — единственный цикл: старт, тик, сигнал и повтор в одной горутине.
// Перед проходом готовые события сворачиваются по приоритету
// ctx.Done > retry > tick > wake, поэтому случайный select не меняет результат.
func (s *Service) runLoop(ctx context.Context, logger *slog.Logger,
	timers runTimers, pass runPassFunc,
) {
	defer timers.stop()

	budget := retryBudget{}
	backoff := false
	next := runTrigger{trigger: TriggerStartup}

	for {
		if ctx.Err() != nil {
			return
		}

		// Таймер снимается до прохода: за время длинного прохода он не должен
		// сработать и породить повтор предыдущего эпизода. Готовые тик и
		// сигнал относятся к этому проходу и сворачиваются в него.
		timers.stopRetry()
		drainTicks(timers.tick())
		drainWake(s.wake)

		result := pass(ctx, next.trigger, next.attempt)
		s.logPassResult(logger, result)

		if result.Outcome == OutcomeCancelled || ctx.Err() != nil {
			return
		}

		switch {
		case cleanPass(result):
			budget.reset()
			timers.stopRetry()
			backoff = false
		case result.Retryable():
			if budget.canSchedule() {
				timers.armRetry(retryDelay(budget.used + 1))
				backoff = true
				break
			}
			if !budget.exhausted {
				budget.exhausted = true
				logRetryExhausted(logger, budget.used, safeRetryReason(result))
			}
			timers.stopRetry()
			backoff = false
		default:
			// permanent_failure и неизвестный неповторяемый исход: ускоренный
			// повтор не взводится, событие исчерпания не пишется.
			budget.exhausted = true
			timers.stopRetry()
			backoff = false
		}

		event, ok := s.waitRunEvent(ctx, timers, &budget, backoff)
		if !ok {
			return
		}
		next = event
	}
}

// waitRunEvent нормализует одновременно готовые каналы в одно событие. В
// Backoff сигнал поглощается, тик снимает таймер и даёт обычный проход.
func (s *Service) waitRunEvent(ctx context.Context, timers runTimers,
	budget *retryBudget, backoff bool,
) (runTrigger, bool) {
	var retryReady, tickReady, wakeReady bool

	for {
		if ctx.Err() != nil {
			return runTrigger{}, false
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
		case retryReady:
			retryReady = false
			// Готовые тик и сигнал сворачиваются в этот проход: он прочитает
			// актуальное состояние purging из PostgreSQL.
			drainTicks(tickC)
			drainWake(s.wake)
			timers.stopRetry()
			if attempt, ok := budget.beginAttempt(); ok {
				return runTrigger{trigger: TriggerRetry, attempt: attempt}, true
			}
			continue
		case tickReady:
			tickReady = false
			// Таймер мог сработать между опросом и обработкой тика: повтор
			// имеет приоритет, поэтому перепроверяем его один раз.
			if timeReady(retryC) {
				retryReady = true
				continue
			}
			timers.stopRetry()
			drainTicks(tickC)
			drainWake(s.wake)
			return runTrigger{trigger: TriggerTick, attempt: 0}, true
		case wakeReady:
			wakeReady = false
			if backoff {
				continue
			}
			return runTrigger{trigger: TriggerWake, attempt: 0}, true
		}

		select {
		case <-ctx.Done():
			return runTrigger{}, false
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

func drainWake(ch chan struct{}) {
	for wakeReadyNow(ch) {
	}
}

// logPassResult сохраняет существующие сообщения о проходе; отдельный
// контракт событий не вводится.
func (s *Service) logPassResult(logger *slog.Logger, result PassResult) {
	if logger == nil {
		return
	}
	if err := result.ResultError(); err != nil {
		logWarn(logger, "проход очистки пространств не выполнен", err)
		return
	}
	if result.Purged > 0 {
		logger.Info("пространства очищены", "count", result.Purged)
	}
}
