package accountpurge

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// errLockManagement — безопасная категория ошибки управления
// advisory-блокировками; sentinel-причины pgadvisory сохраняются отдельно.
var errLockManagement = errors.New("ошибка управления advisory-блокировками")

// errLockAdapter — противоречивый результат подстановки; не превращается в
// ложный пропуск.
var errLockAdapter = errors.New("некорректный результат управления advisory-блокировками")

// guardAcquire — источник результата захвата; подстановка для проверки
// адаптера и фактического пути ProcessDue.
type guardAcquire func(context.Context) (pgadvisory.AcquireResult, func() pgadvisory.ReleaseReport)

// lockCapture — результат захвата; acquired == false без ошибки — штатный
// пропуск по занятости ключа.
type lockCapture struct {
	acquired bool
	err      error
	release  func() lockReport
}

// lockReport — безопасный отчёт освобождения с раздельными Reason и
// CloseReason.
type lockReport struct {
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

// cleanupError сохраняет все sentinel-причины pgadvisory, не выводя текст
// исходной ошибки драйвера.
func (r lockReport) cleanupError() error {
	if r.OK && !r.Excluded && r.CloseError == nil && !r.BudgetExhausted {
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
	switch {
	case r.CloseError != nil:
		causes = append(causes, fmt.Errorf("%w: %w", pgadvisory.ErrCloseFailed, r.CloseError))
	case r.CloseReason != "":
		causes = append(causes, fmt.Errorf("%w: %s", pgadvisory.ErrCloseFailed, r.CloseReason))
	}
	if len(causes) == 0 && (!r.OK || r.Excluded) {
		// Неуспех без отдельной sentinel-причины означает недоказанное
		// управление блокировками: это не штатный пропуск.
		causes = append(causes, cleanupReasonCause(r.Reason))
	}
	if len(causes) == 0 {
		return nil
	}
	return safeLockError("ошибка управления advisory-блокировками", errors.Join(causes...))
}

// cleanupReasonCause переводит безопасную категорию отчёта в sentinel. Для
// неизвестного захвата отдельной sentinel-причины в pgadvisory нет.
func cleanupReasonCause(reason string) error {
	switch pgadvisory.Reason(reason) {
	case pgadvisory.ReasonAdvisoryUnlockFalse:
		return pgadvisory.ErrUnlockFalse
	case pgadvisory.ReasonAdvisoryUnlockFailed:
		return pgadvisory.ErrUnlockFailed
	case pgadvisory.ReasonAdvisoryConnectionCloseFailed:
		return pgadvisory.ErrCloseFailed
	case pgadvisory.ReasonAdvisoryCleanupBudgetExhausted:
		return pgadvisory.ErrCleanupBudgetExhausted
	default:
		return errLockManagement
	}
}

// safeLockCause сохраняет типизированную причину для errors.Is, но не выводит
// её текст.
type safeLockCause struct {
	message string
	cause   error
}

func (e *safeLockCause) Error() string { return e.message }
func (e *safeLockCause) Unwrap() error { return e.cause }

func safeLockError(message string, cause error) error {
	if cause == nil {
		cause = errLockManagement
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, &safeLockCause{message: message, cause: cause})
}

func adapterLockError() error {
	return safeLockError("некорректный результат управления advisory-блокировками", errLockAdapter)
}

// passLockKeys возвращает утверждённый порядок захвата:
// PurgeLockKey → ReconcileLockKey. Значения и число ключей не меняются.
func passLockKeys() []int64 {
	return []int64{spacedeletion.PurgeLockKey, export.ReconcileLockKey}
}

// acquireGuardDefault — production-путь: один вызов pgadvisory.Acquire на
// проход. Соединение Guard не используется для доменных SQL.
func (s *Service) acquireGuardDefault(ctx context.Context) (pgadvisory.AcquireResult, func() pgadvisory.ReleaseReport) {
	result := pgadvisory.Acquire(ctx, s.pool, passLockKeys()...)
	if result.Guard == nil {
		return result, nil
	}
	return result, result.Guard.Release
}

// adaptAcquireResult явно обрабатывает все четыре исхода Acquire. Busy
// сохраняет прежний пропуск, но ошибка cleanup не маскируется под него.
func adaptAcquireResult(result pgadvisory.AcquireResult,
	release func() pgadvisory.ReleaseReport,
) lockCapture {
	switch result.Outcome {
	case pgadvisory.AcquireAcquired:
		if release == nil {
			return lockCapture{err: adapterLockError()}
		}
		var (
			once  sync.Once
			final lockReport
		)
		return lockCapture{
			acquired: true,
			release: func() lockReport {
				once.Do(func() {
					final = lockReportFromRelease(release())
					final = attachCloseReports(final, preparationCloseReports(result))
					final.BudgetExhausted = final.BudgetExhausted || result.BudgetExhausted
				})
				return final
			},
		}
	case pgadvisory.AcquireBusy:
		if !result.HasKey || !knownPassKey(result.Key) {
			return lockCapture{err: adapterLockError()}
		}
		report := acquisitionReport(result)
		if err := report.cleanupError(); err != nil {
			return lockCapture{err: err}
		}
		return lockCapture{}
	case pgadvisory.AcquireFailed:
		return lockCapture{err: acquireFailureError(result)}
	case pgadvisory.AcquireUnknown:
		return lockCapture{err: acquireUnknownError(result)}
	default:
		return lockCapture{err: adapterLockError()}
	}
}

func knownPassKey(key int64) bool {
	for _, candidate := range passLockKeys() {
		if key == candidate {
			return true
		}
	}
	return false
}

// acquisitionReport собирает отчёт о неуспехе подготовки или частичного
// захвата; успешный Close не отменяет неизвестный результат.
func acquisitionReport(result pgadvisory.AcquireResult) lockReport {
	report := lockReport{OK: true}
	if result.Release != nil {
		report = lockReportFromRelease(*result.Release)
	}
	report = attachCloseReports(report, preparationCloseReports(result))
	report.BudgetExhausted = report.BudgetExhausted || result.BudgetExhausted
	switch result.Outcome {
	case pgadvisory.AcquireUnknown:
		report.OK = false
		if report.Reason == "" {
			report.Reason = string(pgadvisory.ReasonAdvisoryAcquireUnknown)
		}
	case pgadvisory.AcquireFailed:
		// Ошибка пула и отмена до получения соединения не доказывают
		// проблему с уже взятыми блокировками. Остальные отказы подготовки
		// означают, что чистота соединения не подтверждена.
		if result.Release == nil && len(result.CloseReports) > 0 &&
			result.Reason == pgadvisory.ReasonAdvisoryAcquireUnknown {
			report.OK = false
			report.Reason = string(pgadvisory.ReasonAdvisoryAcquireUnknown)
		}
	}
	return report
}

// preparationCloseReports исключает последний CloseReport, если он повторяет
// CloseError неуспешного частичного освобождения.
func preparationCloseReports(result pgadvisory.AcquireResult) []pgadvisory.CloseReport {
	reports := result.CloseReports
	if result.Release != nil && !result.Release.OK &&
		result.Release.CloseError != nil && len(reports) > 0 {
		reports = reports[:len(reports)-1]
	}
	return reports
}

func attachCloseReports(report lockReport, reports []pgadvisory.CloseReport) lockReport {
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

func lockReportFromRelease(report pgadvisory.ReleaseReport) lockReport {
	return lockReport{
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

// acquireFailureError сохраняет первичную причину: при неуспешном частичном
// освобождении — cleanup-ошибку, иначе категорию AcquireResult.Reason без
// анализа текста ошибки или состояния контекста.
func acquireFailureError(result pgadvisory.AcquireResult) error {
	report := acquisitionReport(result)
	if result.Release != nil && !result.Release.OK {
		return report.cleanupError()
	}
	base := acquireBaseError(result)
	if cleanupErr := report.cleanupError(); cleanupErr != nil {
		return errors.Join(base, cleanupErr)
	}
	return base
}

func acquireUnknownError(result pgadvisory.AcquireResult) error {
	base := acquireBaseError(result)
	if cleanupErr := acquisitionReport(result).cleanupError(); cleanupErr != nil {
		return errors.Join(base, cleanupErr)
	}
	return base
}

func acquireBaseError(result pgadvisory.AcquireResult) error {
	if result.Reason == pgadvisory.ReasonPostgresUnavailable {
		return safeLockError("PostgreSQL недоступен для advisory-блокировок", result.Err)
	}
	cause := result.Err
	if cause == nil {
		cause = errLockManagement
	}
	return safeLockError("результат захвата advisory-блокировок неизвестен", cause)
}
