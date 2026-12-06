package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// errLockAdapter — противоречивый результат тестового адаптера или
// недопустимая комбинация полей AcquireResult. Ошибка безопасна и не
// превращается в ложный пропуск или успех.
var errLockAdapter = errors.New("некорректный результат управления advisory-блокировками")

// passLockKeys возвращает утверждённый порядок захвата:
// PurgeLockKey → ReconcileLockKey. Ключи не сортируются, значения не
// определяются адаптером.
func passLockKeys() []int64 {
	return []int64{PurgeLockKey, export.ReconcileLockKey}
}

// LockReport — результат освобождения advisory-блокировок прохода. OK
// означает, что все учтённые ключи подтверждённо освобождены, а соединение
// возвращено в пул. Reason — безопасная первичная причина неуспеха,
// CloseReason — отдельная причина отказа Close. BudgetExhausted фиксирует
// исчерпание единого cleanup-бюджета Guard.
//
// HasFailedKey отличает отсутствие проблемного ключа от валидного ключа 0.
type LockReport struct {
	OK              bool
	FailedKey       int64
	HasFailedKey    bool
	UnlockFalse     bool
	UnlockError     error
	CloseError      error
	Excluded        bool
	BudgetExhausted bool
	Reason          string
	CloseReason     string
}

// CleanupError возвращает типизированную безопасную ошибку cleanup. Исходные
// sentinel-причины pgadvisory сохраняются через errors.Is, но их текст не
// выводится: снаружи видна только безопасная категория операции.
func (r LockReport) CleanupError() error {
	if r.OK && r.CloseError == nil && !r.BudgetExhausted {
		return nil
	}
	causes := make([]error, 0, 3)
	switch {
	case r.UnlockFalse:
		causes = append(causes, fmt.Errorf("%w: key %d", pgadvisory.ErrUnlockFalse, r.FailedKey))
	case r.UnlockError != nil:
		causes = append(causes, fmt.Errorf("%w: %w", pgadvisory.ErrUnlockFailed, r.UnlockError))
	}
	if r.BudgetExhausted {
		causes = append(causes, pgadvisory.ErrCleanupBudgetExhausted)
	}
	if r.CloseError != nil {
		causes = append(causes, fmt.Errorf("%w: %w", pgadvisory.ErrCloseFailed, r.CloseError))
	}
	if len(causes) == 0 && !r.OK {
		// Неуспешный отчёт без отдельной sentinel-причины означает
		// недоказанное управление блокировками: для неизвестного захвата и
		// ошибки проверки остатков своей sentinel-причины в pgadvisory нет.
		causes = append(causes, errLockManagement)
	}
	if len(causes) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, &safeCause{
		message: "ошибка управления advisory-блокировками",
		cause:   errors.Join(causes...),
	})
}

// lockRelease — терминальное освобождение Guard. Отдельный тип позволяет
// подставить детерминированный отчёт в unit-тестах, не создавая второй
// production-механизм управления блокировками.
type lockRelease func() pgadvisory.ReleaseReport

// lockCapture — результат захвата блокировок прохода. acquired == false при
// skip или ошибке; outcome хранит конкретную причину пропуска.
type lockCapture struct {
	acquired  bool
	outcome   Outcome
	err       error
	hasReport bool
	report    LockReport
	release   func() LockReport
	// reason — структурированная причина pgadvisory. Она сохраняет
	// происхождение отказа (например, фактический отказ пула) независимо от
	// контекстной ошибки внутри цепочки.
	reason pgadvisory.Reason
}

// lockPass берёт advisory-блокировки прохода очистки пространств и сверки
// экспорта через принятый pgadvisory.Guard. Guard единолично владеет
// выделенным соединением и освобождает ключи в обратном порядке.
func (s *Service) lockPass(ctx context.Context) lockCapture {
	acquire := s.acquireGuard
	if acquire == nil {
		acquire = s.acquireGuardDefault
	}
	result, release := acquire(ctx)
	return adaptAcquireResult(ctx, result, release)
}

// acquireGuardDefault — production-путь: один вызов pgadvisory.Acquire на
// проход с утверждённым порядком ключей. Соединение Guard не используется для
// доменных SQL.
func (s *Service) acquireGuardDefault(ctx context.Context) (pgadvisory.AcquireResult, lockRelease) {
	result := pgadvisory.Acquire(ctx, s.pool, passLockKeys()...)
	if result.Guard == nil {
		return result, nil
	}
	return result, result.Guard.Release
}

// adaptAcquireResult преобразует структурированный результат Guard в
// внутренний lockCapture. Все четыре исхода обрабатываются явно; Busy сам по
// себе не является достаточным основанием для пропуска.
func adaptAcquireResult(ctx context.Context, result pgadvisory.AcquireResult,
	release lockRelease,
) lockCapture {
	switch result.Outcome {
	case pgadvisory.AcquireAcquired:
		if release == nil {
			return lockCapture{err: adapterLockError()}
		}
		var (
			once  sync.Once
			final LockReport
		)
		return lockCapture{
			acquired: true,
			release: func() LockReport {
				once.Do(func() {
					final = lockReportFromRelease(release())
					final = attachCloseReports(final, preparationCloseReports(result))
					final.BudgetExhausted = final.BudgetExhausted || result.BudgetExhausted
				})
				return final
			},
		}
	case pgadvisory.AcquireBusy:
		if !result.HasKey {
			return lockCapture{err: adapterLockError()}
		}
		var outcome Outcome
		switch result.Key {
		case PurgeLockKey:
			outcome = OutcomeSkippedPurgeLock
		case export.ReconcileLockKey:
			outcome = OutcomeSkippedReconcileLock
		default:
			return lockCapture{err: adapterLockError()}
		}
		capture := lockCapture{outcome: outcome}
		if report, ok := acquisitionReport(result); ok {
			capture.hasReport = true
			capture.report = report
		}
		return capture
	case pgadvisory.AcquireFailed:
		report, hasReport := acquisitionReport(result)
		return lockCapture{
			err:       acquireFailureError(ctx, result, report),
			hasReport: hasReport,
			report:    report,
			reason:    result.Reason,
		}
	case pgadvisory.AcquireUnknown:
		report, hasReport := acquisitionReport(result)
		return lockCapture{
			err:       acquireUnknownError(ctx, result, report),
			hasReport: hasReport,
			report:    report,
		}
	default:
		return lockCapture{err: adapterLockError()}
	}
}

// acquisitionReport собирает отчёт о неуспехе подготовки/частичного захвата.
// closeReports содержат ошибки Close исключённых соединений; при неуспешном
// частичном освобождении последний элемент повторяет CloseError из
// ReleaseReport и здесь не дублируется.
//
// Успешный Close исключённого соединения не отменяет ошибку управления
// блокировками: при неизвестном захвате и ошибке проверки остатков доказанного
// освобождения нет, поэтому отчёт обязателен даже без ошибки Close. Ошибка
// получения соединения из пула и отмена родителя до проверки остатков cleanup
// не создают: последняя не оставляет структурированного признака ошибки
// проверки (Reason пуст), а успешный Close сам по себе не доказывает проблему.
// Признак берётся из AcquireResult.Reason, а не из состояния контекста:
// отмена и настоящая ошибка проверки неразличимы по остальным полям.
func acquisitionReport(result pgadvisory.AcquireResult) (LockReport, bool) {
	report := LockReport{OK: true}
	hasReport := false
	if result.Release != nil {
		report = lockReportFromRelease(*result.Release)
		hasReport = true
	}
	report = attachCloseReports(report, preparationCloseReports(result))
	report.BudgetExhausted = report.BudgetExhausted || result.BudgetExhausted
	if report.CloseError != nil || report.BudgetExhausted {
		hasReport = true
	}
	switch result.Outcome {
	case pgadvisory.AcquireUnknown:
		report.OK = false
		if report.Reason == "" {
			report.Reason = string(pgadvisory.ReasonAdvisoryAcquireUnknown)
		}
		hasReport = true
	case pgadvisory.AcquireFailed:
		// Ошибка пула и отмена до получения соединения не доказывают
		// проблему с уже взятыми блокировками; исключённое соединение
		// оставляет CloseReport. Остальные отказы подготовки означают, что
		// чистота соединения не подтверждена. Исчерпание бюджета сохраняется
		// отдельным полем и не подменяет основную причину захвата.
		if result.Release == nil && len(result.CloseReports) > 0 &&
			result.Reason == pgadvisory.ReasonAdvisoryAcquireUnknown {
			report.OK = false
			report.Reason = string(pgadvisory.ReasonAdvisoryAcquireUnknown)
			hasReport = true
		}
	}
	return report, hasReport
}

// preparationCloseReports возвращает ошибки Close, относящиеся к
// предварительным исключениям. Последний отчёт при неуспешном частичном
// освобождении является копией CloseError в ReleaseReport.
func preparationCloseReports(result pgadvisory.AcquireResult) []pgadvisory.CloseReport {
	reports := result.CloseReports
	if result.Release != nil && !result.Release.OK &&
		result.Release.CloseError != nil && len(reports) > 0 {
		reports = reports[:len(reports)-1]
	}
	return reports
}

func attachCloseReports(report LockReport, reports []pgadvisory.CloseReport) LockReport {
	for _, closeReport := range reports {
		if closeReport.Err == nil {
			continue
		}
		report.Excluded = true
		if report.CloseError == nil {
			report.CloseError = closeReport.Err
		} else {
			report.CloseError = errors.Join(report.CloseError, closeReport.Err)
		}
		if report.CloseReason == "" {
			report.CloseReason = string(closeReport.Reason)
		}
	}
	return report
}

// acquireFailureError сохраняет типизированную cleanup-причину, если она
// есть. Иначе ошибка получения соединения относится к postgres_unavailable,
// а ошибка проверки/подготовки — к advisory_acquire_unknown. Завершение
// родителя и локальный deadline операции различает lockCaptureReason по
// отдельно переданному родительскому контексту, а не по тексту ошибки.
func acquireFailureError(ctx context.Context, result pgadvisory.AcquireResult,
	report LockReport,
) error {
	if result.Release != nil {
		// Неуспешное частичное освобождение: первична причина Release, а не
		// факт занятости второго ключа.
		if err := report.CleanupError(); err != nil {
			return err
		}
	}
	var base error
	switch {
	case ctx.Err() != nil:
		base = unavailable(ctx.Err())
	case result.Reason == pgadvisory.ReasonPostgresUnavailable:
		// Структурная причина важнее формы ошибки: закрытый пул может не дать
		// pgx-ошибку, но остаётся недоступностью PostgreSQL для категории reason.
		base = fmt.Errorf("%w: %w", unavailable(result.Err), errPostgresUnavailable)
	default:
		err := result.Err
		if err == nil {
			err = errLockAdapter
		}
		base = unavailable(markLockManagement(err))
	}
	if cleanupErr := report.CleanupError(); cleanupErr != nil {
		return errors.Join(base, cleanupErr)
	}
	return base
}

// acquireUnknownError не продолжает доменную обработку и не доказывает
// освобождение ключей. Неизвестный результат всегда относится к
// advisory_acquire_unknown: ошибка контекста помечается как ошибка управления
// блокировками, остальные причины не переклассифицируются по структуре пула.
// Окончательную категорию с учётом состояния родителя возвращает
// lockCaptureReason; ошибки Close подготовки сохраняются в цепочке отдельно.
func acquireUnknownError(ctx context.Context, result pgadvisory.AcquireResult,
	report LockReport,
) error {
	var base error
	switch {
	case ctx.Err() != nil:
		base = unavailable(markLockManagement(ctx.Err()))
	default:
		err := result.Err
		if err == nil {
			err = errLockAdapter
		}
		base = unavailable(markLockManagement(err))
	}
	if cleanupErr := report.CleanupError(); cleanupErr != nil {
		return errors.Join(base, cleanupErr)
	}
	return base
}

func adapterLockError() error {
	return unavailable(markLockManagement(errLockAdapter))
}

func lockReportFromRelease(report pgadvisory.ReleaseReport) LockReport {
	return LockReport{
		OK:              report.OK,
		FailedKey:       report.FailedKey,
		HasFailedKey:    report.HasFailedKey,
		UnlockFalse:     report.UnlockFalse,
		UnlockError:     report.UnlockError,
		CloseError:      report.CloseError,
		Excluded:        report.Excluded,
		BudgetExhausted: report.BudgetExhausted,
		Reason:          string(report.Reason),
		CloseReason:     string(report.CloseReason),
	}
}

func skipReason(outcome Outcome) string {
	switch outcome {
	case OutcomeSkippedPurgeLock:
		return "purge_lock_busy"
	case OutcomeSkippedReconcileLock:
		return "reconcile_lock_busy"
	default:
		return ""
	}
}

// lockCaptureReason классифицирует неуспешный захват. Родительский контекст
// имеет наивысший приоритет: его завершение означает context_cancelled даже
// при одновременном отказе пула. Ошибки проверки остатков и неизвестный захват
// относятся к advisory_acquire_unknown, фактический отказ пула сохраняет
// postgres_unavailable. Самостоятельные cleanup-причины различаются по
// первичности: unlock остаётся важнее исчерпания бюджета и ошибки Close.
func lockCaptureReason(parent context.Context, reason pgadvisory.Reason, err error) string {
	switch {
	case parent != nil && parent.Err() != nil:
		// Завершение родителя по context.Canceled или собственному
		// context.DeadlineExceeded означает cancelled. Состояние родителя
		// проверяется отдельно от производного контекста CheckDue, чтобы
		// его собственный deadline не был принят за остановку родителя.
		return "context_cancelled"
	case errors.Is(err, errLockManagement):
		return "advisory_acquire_unknown"
	case reason == pgadvisory.ReasonPostgresUnavailable:
		// Фактический отказ получения соединения из пула сохраняет свою
		// категорию даже тогда, когда его цепочка содержит локальный
		// context.Canceled или context.DeadlineExceeded (connect_timeout).
		// Ошибка Close подготовки сохраняется отдельно в CleanupReason.
		return string(pgadvisory.ReasonPostgresUnavailable)
	case errors.Is(err, pgadvisory.ErrUnlockFalse):
		return "advisory_unlock_false"
	case errors.Is(err, pgadvisory.ErrUnlockFailed):
		return "advisory_unlock_failed"
	case errors.Is(err, pgadvisory.ErrCleanupBudgetExhausted):
		return "advisory_cleanup_budget_exhausted"
	case errors.Is(err, pgadvisory.ErrCloseFailed):
		return "advisory_connection_close_failed"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// Локальная отмена или собственный deadline инфраструктурной
		// операции при живом родителе: результат захвата не доказан, но
		// недоступность PostgreSQL не установлена.
		return "advisory_acquire_unknown"
	default:
		return "postgres_unavailable"
	}
}
