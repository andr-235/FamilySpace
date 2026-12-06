package spacedeletion

import (
	"context"
	"fmt"
	"time"
)

// Outcome — закрытый набор исходов одного прохода очистки пространств.
//
// Исход вычисляется централизованно в passFacts.result по фактическим шагам
// прохода, а не по числу очищенных пространств. Новые значения добавляются
// только вместе с изменением design §5.
type Outcome string

const (
	OutcomeNoWork               Outcome = "no_work"
	OutcomeSucceeded            Outcome = "succeeded"
	OutcomePartial              Outcome = "partial"
	OutcomeSkippedPurgeLock     Outcome = "skipped_purge_lock"
	OutcomeSkippedReconcileLock Outcome = "skipped_reconcile_lock"
	OutcomeRetryableFailure     Outcome = "retryable_failure"
	OutcomeTimeout              Outcome = "timeout"
	OutcomeCancelled            Outcome = "cancelled"
	OutcomePermanentFailure     Outcome = "permanent_failure"
)

// valid сообщает, входит ли значение в закрытый набор. Нулевое и неизвестное
// значение не считается успешным исходом.
func (o Outcome) valid() bool {
	switch o {
	case OutcomeNoWork,
		OutcomeSucceeded,
		OutcomePartial,
		OutcomeSkippedPurgeLock,
		OutcomeSkippedReconcileLock,
		OutcomeRetryableFailure,
		OutcomeTimeout,
		OutcomeCancelled,
		OutcomePermanentFailure:
		return true
	default:
		return false
	}
}

// Trigger — источник запуска прохода. В разделе 1 только значение
// фиксируется в результате; сам событийный планировщик появится в разделе 3.
type Trigger string

const (
	TriggerStartup Trigger = "startup"
	TriggerTick    Trigger = "tick"
	TriggerWake    Trigger = "wake"
	TriggerRetry   Trigger = "retry"
)

// PassResult — типизированный результат одного прохода. Это внутренний
// контракт пакета: публичные ProcessDue и CheckDue сохраняют прежние
// сигнатуры и являются тонкими обёртками.
type PassResult struct {
	Outcome      Outcome
	Trigger      Trigger
	Attempt      int
	Purged       int
	Failed       int
	Transitioned int
	Duration     time.Duration

	// Err — первая ошибка прохода. Наружу через существующие обёртки она
	// передаётся в прежнем виде и не журналируется сырым текстом.
	Err error

	// CleanupFailed — true, если освобождение advisory-блокировок или
	// закрытие исключённого соединения не подтверждено. Не является десятым
	// исходом и не заменяет счётчики фактической работы.
	CleanupFailed bool
	// CleanupReason — закрытая безопасная категория причины (design §10.2).
	CleanupReason string
}

// Retryable сообщает, разрешён ли ускоренный повтор для исхода. Метод только
// классифицирует исход и не запускает повторы и таймеры.
func (r PassResult) Retryable() bool {
	switch r.Outcome {
	case OutcomePartial,
		OutcomeSkippedPurgeLock,
		OutcomeSkippedReconcileLock,
		OutcomeRetryableFailure,
		OutcomeTimeout:
		return true
	default:
		return false
	}
}

// ResultError возвращает первую ошибку прохода. Имя отличается от поля Err:
// в Go поле и метод одного типа не могут иметь одинаковое имя. Метод не
// называется Error(), чтобы PassResult не стал реализацией error неявно.
func (r PassResult) ResultError() error {
	return r.Err
}

// Valid сообщает, что исход входит в закрытый набор.
func (r PassResult) Valid() bool {
	return r.Outcome.valid()
}

// passFacts — фактические наблюдения прохода, из которых централизованно
// вычисляется Outcome. Тесты конструируют факты напрямую, чтобы покрыть
// смешанные ситуации без реальной базы и S3.
//
// Классификация отдельной причины и агрегация фактов разделены:
// classifyFailure/classifyPassFailure дают класс одной причины, recordError
// накапливает факты, result выбирает приоритетный исход. Отдельной
// классификации внутри result нет.
type passFacts struct {
	trigger  Trigger
	attempt  int
	duration time.Duration

	// parentErr и passErr — снимки состояния контекстов на момент завершения
	// прохода. Снимок passErr делается до отмены производного контекста.
	parentErr error
	passErr   error

	purged       int
	failed       int
	transitioned int

	firstErr     error
	firstClass   failureClass
	permanentErr error

	skip         Outcome
	workObserved bool
	incomplete   bool

	cleanupFailed bool
	cleanupReason string
	cleanupErr    error
}

// recordError накапливает ошибку шага и классифицирует её тем же
// классификатором, который проверяют unit-тесты. Первая ошибка сохраняется по
// контракту, а более поздняя постоянная ошибка учитывается отдельно, чтобы
// определить более приоритетный Outcome. Отмена родителя здесь не
// накапливается: её доказывает только снимок parentErr в outcomeClass, иначе
// локальная отмена операции ошибочно перекрыла бы прогресс и повтор.
func (f *passFacts) recordError(err error) {
	if err == nil {
		return
	}
	class := classifyFailure(err)
	if f.firstErr == nil {
		f.firstErr = err
		f.firstClass = class
	}
	if class == failurePermanent && f.permanentErr == nil {
		f.permanentErr = err
	}
}

// outcomeClass выбирает класс причины всего прохода по строгому приоритету:
// отмена родителя > timeout PassTimeout > постоянная ошибка среди шагов >
// класс первой ошибки. Отмена родителя и истечение PassTimeout определяются
// снимками контекстов, а не наличием context.Canceled в ошибке шага, поэтому
// локальная отмена операции не повышается до cancelled. Классы transient и
// unknown остаются различимыми в firstClass, даже если дают одинаковый исход.
func (f passFacts) outcomeClass() failureClass {
	class := classifyPassFailure(f.parentErr, f.passErr, f.firstErr)
	switch class {
	case failureCancelled, failureTimeout, failurePermanent:
		return class
	}
	if f.permanentErr != nil {
		return failurePermanent
	}
	return class
}

func (f *passFacts) mergeCleanup(report LockReport) {
	if report.OK && report.CloseError == nil && !report.BudgetExhausted {
		return
	}
	f.cleanupFailed = true
	if f.cleanupReason == "" {
		if reason := cleanupReason(report); reason != "" {
			f.cleanupReason = reason
		}
	}
	if f.cleanupErr == nil {
		f.cleanupErr = report.CleanupError()
	}
}

// result — единственный классификатор прохода. Приоритет строгий:
// cancelled > timeout > permanent_failure > partial > retryable_failure >
// skipped_* > succeeded > no_work. Счётчики фактического прогресса
// сохраняются при любом исходе.
func (f passFacts) result() PassResult {
	result := PassResult{
		Trigger:       f.trigger,
		Attempt:       f.attempt,
		Purged:        f.purged,
		Failed:        f.failed,
		Transitioned:  f.transitioned,
		Duration:      f.duration,
		CleanupFailed: f.cleanupFailed,
		CleanupReason: f.cleanupReason,
	}

	switch f.outcomeClass() {
	case failureCancelled:
		result.Outcome = OutcomeCancelled
		result.Err = passContextError(context.Canceled)
	case failureTimeout:
		result.Outcome = OutcomeTimeout
		result.Err = passContextError(context.DeadlineExceeded)
	case failurePermanent:
		result.Outcome = OutcomePermanentFailure
		result.Err = f.firstErr
		if result.Err == nil {
			result.Err = f.permanentErr
		}
	default:
		switch {
		case f.cleanupFailed:
			result.Outcome = failureOutcome(f.purged)
			result.Err = f.firstErr
			if result.Err == nil {
				// При отсутствии первичной ошибки cleanup-причина
				// сохраняется типизированно через безопасную обёртку
				// ErrUnavailable.
				result.Err = f.cleanupErr
			}
			if result.Err == nil {
				result.Err = ErrUnavailable
			}
		case f.firstErr != nil:
			result.Outcome = failureOutcome(f.purged)
			result.Err = f.firstErr
		case f.skip != "":
			result.Outcome = f.skip
		case f.incomplete:
			// Переход подтверждён, но работа тем же проходом не завершена.
			// При частичном прогрессе это partial, без прогресса —
			// retryable_failure.
			result.Outcome = failureOutcome(f.purged)
			result.Err = passContextError(errIncompleteWork)
		case f.workObserved:
			result.Outcome = OutcomeSucceeded
		default:
			result.Outcome = OutcomeNoWork
		}
	}
	return result
}

func failureOutcome(purged int) Outcome {
	if purged > 0 {
		return OutcomePartial
	}
	return OutcomeRetryableFailure
}

// passContextError сохраняет совместимость с существующими вызывающими
// сторонами: ошибка остаётся ErrUnavailable, но errors.Is продолжает видеть
// исходную причину.
func passContextError(err error) error {
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
