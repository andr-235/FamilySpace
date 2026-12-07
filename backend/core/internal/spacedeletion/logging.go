package spacedeletion

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// purgeComponent — единственное значение поля component событий очистки.
const purgeComponent = "spacedeletion"

// purgeEvent — закрытый перечень диагностических событий очистки: неизвестный
// тип не пишется, поэтому перечень нельзя расширить случайным вызовом.
type purgeEvent string

const (
	purgeEventPassStarted      purgeEvent = "space_purge_pass_started"
	purgeEventPassFinished     purgeEvent = "space_purge_pass_finished"
	purgeEventPassSkipped      purgeEvent = "space_purge_pass_skipped"
	purgeEventRetryScheduled   purgeEvent = "space_purge_retry_scheduled"
	purgeEventRetryExhausted   purgeEvent = "space_purge_retry_exhausted"
	purgeEventPassIncomplete   purgeEvent = "space_purge_incomplete"
	purgeEventSchedulerStopped purgeEvent = "space_purge_scheduler_stopped"
)

// Безопасные категории причины: закрытый набор design §10.2 и delta spec.
const (
	reasonPurgeLockBusy                  = "purge_lock_busy"
	reasonReconcileLockBusy              = "reconcile_lock_busy"
	reasonPostgresUnavailable            = "postgres_unavailable"
	reasonS3Unavailable                  = "s3_unavailable"
	reasonPassTimeout                    = "pass_timeout"
	reasonPartialFailure                 = "partial_failure"
	reasonDataInconsistency              = "data_inconsistency"
	reasonContextCancelled               = "context_cancelled"
	reasonAdvisoryAcquireFailed          = "advisory_acquire_failed"
	reasonAdvisoryAcquireUnknown         = "advisory_acquire_unknown"
	reasonAdvisoryUnlockFailed           = "advisory_unlock_failed"
	reasonAdvisoryUnlockFalse            = "advisory_unlock_false"
	reasonAdvisoryConnectionCloseFailed  = "advisory_connection_close_failed"
	reasonAdvisoryCleanupBudgetExhausted = "advisory_cleanup_budget_exhausted"
)

var purgeReasons = map[string]struct{}{
	reasonPurgeLockBusy:                  {},
	reasonReconcileLockBusy:              {},
	reasonPostgresUnavailable:            {},
	reasonS3Unavailable:                  {},
	reasonPassTimeout:                    {},
	reasonPartialFailure:                 {},
	reasonDataInconsistency:              {},
	reasonContextCancelled:               {},
	reasonAdvisoryAcquireFailed:          {},
	reasonAdvisoryAcquireUnknown:         {},
	reasonAdvisoryUnlockFailed:           {},
	reasonAdvisoryUnlockFalse:            {},
	reasonAdvisoryConnectionCloseFailed:  {},
	reasonAdvisoryCleanupBudgetExhausted: {},
}

// purgeEventFields — закрытый allowlist каждого события. `attempts` разрешён
// только для retry_exhausted: таблица design §10.1 требует его, а общий
// перечень полей его не повторяет (редакционное расхождение, синхронизировано
// в delta spec core-api).
var purgeEventFields = map[purgeEvent]map[string]struct{}{
	purgeEventPassStarted: {
		"event": {}, "component": {}, "trigger": {}, "attempt": {},
	},
	purgeEventPassFinished: {
		"event": {}, "component": {}, "outcome": {}, "purged": {}, "failed": {},
		"transitioned": {}, "duration_ms": {},
	},
	purgeEventPassSkipped: {
		"event": {}, "component": {}, "outcome": {}, "reason": {},
		"duration_ms": {},
	},
	purgeEventRetryScheduled: {
		"event": {}, "component": {}, "attempt": {}, "delay_ms": {}, "reason": {},
	},
	purgeEventRetryExhausted: {
		"event": {}, "component": {}, "attempts": {}, "reason": {},
	},
	purgeEventPassIncomplete: {
		"event": {}, "component": {}, "outcome": {}, "purged": {}, "failed": {},
		"transitioned": {}, "duration_ms": {}, "reason": {},
	},
	purgeEventSchedulerStopped: {
		"event": {}, "component": {}, "reason": {},
	},
}

var purgeEventMessages = map[purgeEvent]string{
	purgeEventPassStarted:      "проход очистки пространств начат",
	purgeEventPassFinished:     "проход очистки пространств завершён",
	purgeEventPassSkipped:      "проход очистки пространств пропущен",
	purgeEventRetryScheduled:   "ускоренный повтор очистки пространств запланирован",
	purgeEventRetryExhausted:   "бюджет ускоренных повторов очистки исчерпан",
	purgeEventPassIncomplete:   "проход очистки пространств не завершён",
	purgeEventSchedulerStopped: "планировщик очистки пространств остановлен",
}

// emitPurgeEvent — единственная точка записи события очистки: поле вне
// allowlist события отбрасывается, reason проверяется по закрытому набору,
// вложенные группы не пропускаются и не могут скрыть запрещённые данные.
func emitPurgeEvent(logger *slog.Logger, level slog.Level, event purgeEvent,
	attrs ...slog.Attr,
) {
	if logger == nil {
		return
	}
	allowed, ok := purgeEventFields[event]
	if !ok {
		return
	}
	out := make([]slog.Attr, 0, len(attrs)+2)
	out = append(out, slog.String("event", string(event)))
	out = append(out, slog.String("component", purgeComponent))
	for _, attr := range attrs {
		if attr.Key == "event" || attr.Key == "component" {
			continue
		}
		if _, permitted := allowed[attr.Key]; !permitted {
			continue
		}
		switch attr.Value.Kind() {
		case slog.KindString:
			if attr.Key == "reason" {
				attr = slog.String(attr.Key, sanitizeReason(attr.Value.String()))
			}
		case slog.KindInt64:
		default:
			continue
		}
		out = append(out, attr)
	}
	logger.LogAttrs(context.Background(), level, purgeEventMessages[event], out...)
}

// sanitizeReason не допускает произвольную строку в закрытое поле reason.
func sanitizeReason(reason string) string {
	if _, ok := purgeReasons[reason]; ok {
		return reason
	}
	return reasonPartialFailure
}

// logPurgePassStarted фиксирует начало прохода: одно событие на проход.
func logPurgePassStarted(logger *slog.Logger, trigger Trigger, attempt int) {
	emitPurgeEvent(logger, slog.LevelInfo, purgeEventPassStarted,
		slog.String("trigger", string(trigger)),
		slog.Int("attempt", attempt),
	)
}

// logPurgePassTerminal пишет единственное терминальное событие прохода:
// отмена контекста — info, остальные незавершённые исходы — warn.
func logPurgePassTerminal(logger *slog.Logger, result PassResult) {
	duration := slog.Int64("duration_ms", result.Duration.Milliseconds())
	switch result.Outcome {
	case OutcomeNoWork, OutcomeSucceeded:
		emitPurgeEvent(logger, slog.LevelInfo, purgeEventPassFinished,
			slog.String("outcome", string(result.Outcome)),
			slog.Int("purged", result.Purged),
			slog.Int("failed", result.Failed),
			slog.Int("transitioned", result.Transitioned),
			duration,
		)
	case OutcomeSkippedPurgeLock, OutcomeSkippedReconcileLock:
		emitPurgeEvent(logger, slog.LevelWarn, purgeEventPassSkipped,
			slog.String("outcome", string(result.Outcome)),
			slog.String("reason", skipReason(result.Outcome)),
			duration,
		)
	case OutcomePartial, OutcomeRetryableFailure, OutcomeTimeout, OutcomeCancelled,
		OutcomePermanentFailure:
		level := slog.LevelWarn
		if result.Outcome == OutcomeCancelled {
			level = slog.LevelInfo
		}
		emitPurgeEvent(logger, level, purgeEventPassIncomplete,
			slog.String("outcome", string(result.Outcome)),
			slog.Int("purged", result.Purged),
			slog.Int("failed", result.Failed),
			slog.Int("transitioned", result.Transitioned),
			duration,
			slog.String("reason", safePassReason(result)),
		)
	default:
		// Значение вне закрытого набора не описывается событием: неприменимые
		// поля не подставляются, контракт событий не расширяется.
	}
}

// logPurgeRetryScheduled пишется только после фактического взведения таймера;
// attempt — номер начинающейся ускоренной попытки.
func logPurgeRetryScheduled(logger *slog.Logger, attempt int, delay time.Duration,
	result PassResult,
) {
	emitPurgeEvent(logger, slog.LevelWarn, purgeEventRetryScheduled,
		slog.Int("attempt", attempt),
		slog.Int64("delay_ms", delay.Milliseconds()),
		slog.String("reason", safePassReason(result)),
	)
}

// logPurgeRetryExhausted пишется один раз на эпизод исчерпания бюджета.
func logPurgeRetryExhausted(logger *slog.Logger, attempts int, result PassResult) {
	emitPurgeEvent(logger, slog.LevelWarn, purgeEventRetryExhausted,
		slog.Int("attempts", attempts),
		slog.String("reason", safePassReason(result)),
	)
}

// logPurgeSchedulerStopped пишется один раз на завершение Run: отмена
// контекста или исход cancelled.
func logPurgeSchedulerStopped(logger *slog.Logger) {
	emitPurgeEvent(logger, slog.LevelInfo, purgeEventSchedulerStopped,
		slog.String("reason", reasonContextCancelled),
	)
}

// safePassReason — единственный классификатор безопасной категории прохода:
// его используют и терминальное событие, и события повторов, поэтому второй
// классификации для retry нет. Сырой текст ошибки не анализируется.
func safePassReason(result PassResult) string {
	switch result.Outcome {
	case OutcomeNoWork, OutcomeSucceeded:
		return ""
	case OutcomeSkippedPurgeLock:
		return reasonPurgeLockBusy
	case OutcomeSkippedReconcileLock:
		return reasonReconcileLockBusy
	case OutcomeTimeout:
		return reasonPassTimeout
	case OutcomeCancelled:
		return reasonContextCancelled
	case OutcomePermanentFailure:
		return reasonDataInconsistency
	case OutcomePartial, OutcomeRetryableFailure:
		if reason := reasonFromError(result.Err); reason != "" {
			return reason
		}
		if result.CleanupReason != "" {
			return sanitizeReason(result.CleanupReason)
		}
		return reasonPartialFailure
	default:
		return reasonPartialFailure
	}
}

// reasonFromError выбирает категорию по типизированным признакам ошибки
// (errors.Is/errors.As), а не по тексту. Первичная причина операции имеет
// приоритет над вторичной cleanup-ошибкой: очистка не перезаписывает отказ
// захвата или доменную ошибку (design §9.3.8.5, §10.2). Cleanup-категория
// выбирается только при отсутствии собственной причины операции, а внутри
// cleanup сохраняется приоритет unlock → бюджет → Close. Пустая строка —
// причина не распознана.
func reasonFromError(err error) string {
	if err == nil {
		return ""
	}
	if reason := operationReason(err); reason != "" {
		return reason
	}
	if reason := cleanupErrorReason(err); reason != "" {
		return reason
	}
	if typedPostgres(err) {
		return reasonPostgresUnavailable
	}
	return ""
}

// operationReason выбирает категорию самой операции: захвата блокировок,
// доменного шага или хранилища. Эти причины первичны по отношению к cleanup и
// проверяются до его sentinel-ошибок.
func operationReason(err error) string {
	switch {
	case errors.Is(err, errPermanentData):
		return reasonDataInconsistency
	case errors.Is(err, errIncompleteWork):
		return reasonPartialFailure
	case errors.Is(err, errStorageUnavailable):
		return reasonS3Unavailable
	case errors.Is(err, errPostgresUnavailable):
		return reasonPostgresUnavailable
	case errors.Is(err, pgadvisory.ErrNoKeys), errors.Is(err, pgadvisory.ErrDuplicateKey),
		errors.Is(err, pgadvisory.ErrNoPool):
		// Доказанный отказ до отправки команды захвата: сервер не выполнял
		// захват, поэтому это не «неизвестный результат».
		return reasonAdvisoryAcquireFailed
	case errors.Is(err, errLockManagement):
		return reasonAdvisoryAcquireUnknown
	default:
		return ""
	}
}

// cleanupErrorReason выбирает категорию cleanup только при отсутствии
// первичной причины операции. Порядок отражает утверждённую первичность:
// unlock остаётся важнее исчерпания бюджета, а Close не заменяет ни то, ни
// другое (design §9.3.8.5).
func cleanupErrorReason(err error) string {
	switch {
	case errors.Is(err, pgadvisory.ErrUnlockFalse):
		return reasonAdvisoryUnlockFalse
	case errors.Is(err, pgadvisory.ErrUnlockFailed):
		return reasonAdvisoryUnlockFailed
	case errors.Is(err, pgadvisory.ErrCleanupBudgetExhausted):
		return reasonAdvisoryCleanupBudgetExhausted
	case errors.Is(err, pgadvisory.ErrCloseFailed):
		return reasonAdvisoryConnectionCloseFailed
	default:
		return ""
	}
}
