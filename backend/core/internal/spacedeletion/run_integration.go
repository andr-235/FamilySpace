//go:build integration

package spacedeletion

import (
	"context"
	"log/slog"
	"time"
)

// ManagedRunTimers — управляемые таймеры цикла Run для интеграционных тестов.
// Контракт совпадает с production-таймерами: Retry возвращает nil, пока таймер
// не взведён, а ArmRetry заменяет задержку следующего срабатывания.
type ManagedRunTimers interface {
	Tick() <-chan time.Time
	Retry() <-chan time.Time
	ArmRetry(time.Duration)
	StopRetry()
	Stop()
}

// RunWithManagedTimers запускает production-цикл Run с подставными таймерами,
// чтобы интеграционный тест не ждал реальные 15/30/60 секунд. Метод существует
// только в сборке с тегом integration и не входит в production-бинарник.
func (s *Service) RunWithManagedTimers(ctx context.Context, logger *slog.Logger,
	timers ManagedRunTimers,
) {
	if ctx.Err() != nil {
		logPurgeSchedulerStopped(logger)
		return
	}
	s.runLoop(ctx, logger, managedTimersAdapter{timers},
		func(passCtx context.Context, trigger Trigger, attempt int) PassResult {
			return s.processPass(passCtx, trigger, attempt, logger)
		})
}

// SignalPurgeNeededForIntegration отправляет production-сигнал Wake. Метод
// существует только в сборке с тегом integration.
func (s *Service) SignalPurgeNeededForIntegration() {
	s.signalPurgeNeeded()
}

type managedTimersAdapter struct {
	timers ManagedRunTimers
}

func (a managedTimersAdapter) tick() <-chan time.Time { return a.timers.Tick() }

func (a managedTimersAdapter) retry() <-chan time.Time { return a.timers.Retry() }

func (a managedTimersAdapter) armRetry(delay time.Duration) { a.timers.ArmRetry(delay) }

func (a managedTimersAdapter) stopRetry() { a.timers.StopRetry() }

func (a managedTimersAdapter) stop() { a.timers.Stop() }
