package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Внутренние sentinel-ошибки. Они не заменяют публичные ошибки пакета и не
// меняют HTTP-ответы.
var (
	// errPermanentData — подтверждённое постоянное нарушение данных:
	// ключ манифеста вне пространства, нестабильный манифест, нарушение
	// описанного инварианта. Ускоренный повтор для него не планируется.
	errPermanentData = errors.New("постоянное нарушение данных очистки")
	// errIncompleteWork — переход в purging подтверждён, но физическая
	// очистка тем же проходом не завершена и ошибки нет. Такой проход не
	// считается succeeded.
	errIncompleteWork = errors.New("незавершённая работа прохода очистки")
	// errLockManagement — ошибка управления advisory-блокировками:
	// получение/подготовка соединения, проверка остатков или неизвестный
	// результат захвата. Освобождение ключей сообщает о себе отдельными
	// sentinel-причинами pgadvisory, сохраняемыми через errors.Is.
	errLockManagement = errors.New("ошибка управления advisory-блокировками")
	// errStorageUnavailable — типизированный маркер отказа S3: позволяет
	// выбрать безопасную категорию s3_unavailable без анализа текста ошибки.
	errStorageUnavailable = errors.New("хранилище S3 недоступно")
	// errPostgresUnavailable — маркер фактического отказа пула. Структурная
	// причина захвата важнее формы ошибки: закрытый пул не всегда даёт pgx-
	// ошибку, но остаётся недоступностью PostgreSQL.
	errPostgresUnavailable = errors.New("PostgreSQL недоступен")
)

// failureClass — внутренняя классификация ошибки. Она не является Outcome:
// итоговый исход вычисляется по совокупности фактов прохода.
type failureClass int

const (
	failureNone failureClass = iota
	failureTransient
	failureTimeout
	failureCancelled
	failurePermanent
	failureUnknown
	failureLock
)

// classifyFailure классифицирует ошибку без сведений о контексте прохода.
// context.Canceled/DeadlineExceeded здесь означают локальную отмену или
// собственный deadline операции, а не остановку прохода: отмена
// родительского контекста доказывается только снимком parentErr в
// classifyPassFailure. Поэтому локальная отмена остаётся повторяемой.
func classifyFailure(err error) failureClass {
	if err == nil {
		return failureNone
	}
	if errors.Is(err, errPermanentData) {
		return failurePermanent
	}
	if errors.Is(err, context.Canceled) {
		return failureTransient
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failureTimeout
	}
	if errors.Is(err, errLockManagement) {
		return failureLock
	}
	if transientPostgres(err) || transientS3(err) {
		return failureTransient
	}
	return failureUnknown
}

// classifyPassFailure различает отмену родителя, истечение PassTimeout,
// собственный deadline инфраструктурной операции и неизвестный сбой. Отмена
// родительского контекста имеет наивысший приоритет; локальная отмена операции
// при живых родителе и PassTimeout остаётся повторяемой временной ошибкой.
//
// parentErr и passErr — снимки состояния контекстов, а не сами контексты:
// результат прохода вычисляется после отмены производного контекста, поэтому
// снимок обязан быть сделан до неё (processPass).
func classifyPassFailure(parentErr, passErr, err error) failureClass {
	if parentErr != nil {
		return failureCancelled
	}
	if errors.Is(passErr, context.DeadlineExceeded) {
		return failureTimeout
	}
	class := classifyFailure(err)
	if class == failureTimeout {
		// DeadlineExceeded при живом PassTimeout — собственный deadline
		// операции (например, S3), а не истечение бюджета прохода.
		return failureTransient
	}
	return class
}

// transientPostgres распознаёт временные ошибки PostgreSQL по типам pgx:
// ошибки соединения, SQLSTATE класса 08/53 и ошибки, помеченные драйвером
// как безопасные для повтора.
func transientPostgres(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if strings.HasPrefix(pgErr.Code, "08") || strings.HasPrefix(pgErr.Code, "53") {
			return true
		}
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}
	if pgconn.SafeToRetry(err) {
		return true
	}
	return pgconn.Timeout(err)
}

// transientS3 распознаёт временную недоступность S3 по типизированным
// признакам AWS SDK: HTTP 429/5xx, известные коды временных отказов и
// сетевой таймаут. Текст ошибки не анализируется.
func transientS3(err error) bool {
	var statusCoder interface{ HTTPStatusCode() int }
	if errors.As(err, &statusCoder) {
		code := statusCoder.HTTPStatusCode()
		if code == 429 || code >= 500 {
			return true
		}
	}
	var apiCoder interface{ ErrorCode() string }
	if errors.As(err, &apiCoder) {
		switch apiCoder.ErrorCode() {
		case "SlowDown", "ServiceUnavailable", "InternalError", "InternalFailure",
			"RequestTimeout", "RequestTimeoutException", "Throttling":
			return true
		}
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// safeCause сохраняет типизированную причину S3/PostgreSQL/контекста для
// классификации, но не выводит её текст в журнал: сообщение содержит только
// безопасное описание операции.
type safeCause struct {
	message string
	cause   error
}

func (e *safeCause) Error() string { return e.message }
func (e *safeCause) Unwrap() error { return e.cause }

func storageUnavailable(cause error, message string) error {
	return fmt.Errorf("%w: %w", ErrUnavailable, &safeCause{
		message: message,
		cause:   fmt.Errorf("%w: %w", errStorageUnavailable, cause),
	})
}

// postgresUnavailable оборачивает ошибку PostgreSQL, сохраняя исходный тип для
// errors.As и классификации по SQLSTATE. В сообщение попадает только SQLSTATE,
// но не Message/Detail/Hint/Where исходной ошибки.
func postgresUnavailable(cause error) error {
	message := "ошибка PostgreSQL"
	var pgErr *pgconn.PgError
	if errors.As(cause, &pgErr) && pgErr.Code != "" {
		message = "ошибка PostgreSQL (SQLSTATE " + pgErr.Code + ")"
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, &safeCause{message: message, cause: cause})
}

// typedPostgres сообщает, что ошибку нужно сохранять как типизированную
// причину PostgreSQL: серверный PgError, ошибка соединения pgx или признак
// безопасного повтора/таймаута драйвера.
func typedPostgres(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return true
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}
	return pgconn.SafeToRetry(err) || pgconn.Timeout(err)
}

// permanentData создаёт ошибку подтверждённого постоянного нарушения данных,
// сохраняя совместимость с публичной ErrUnavailable.
func permanentData(message string) error {
	return fmt.Errorf("%w: %w: %s", ErrUnavailable, errPermanentData, message)
}

// markLockManagement помечает ошибку управления блокировками, сохраняя
// исходную причину для errors.Is.
func markLockManagement(err error) error {
	if err == nil {
		return errLockManagement
	}
	if errors.Is(err, errLockManagement) {
		return err
	}
	return fmt.Errorf("%w: %w", errLockManagement, err)
}

// cleanupReason возвращает закрытую безопасную категорию первичной причины
// неуспешного освобождения (design §9.3.8.5, §10.2). Ошибка unlock остаётся
// первичной и не заменяется исчерпанием бюджета или ошибкой Close; причина
// Close сохраняется отдельно в LockReport.CloseReason. Пустая строка означает,
// что отчёт не содержит известной причины.
func cleanupReason(report LockReport) string {
	if report.Reason != "" {
		return report.Reason
	}
	switch {
	case report.UnlockFalse:
		return "advisory_unlock_false"
	case report.UnlockError != nil:
		return "advisory_unlock_failed"
	case report.BudgetExhausted:
		return "advisory_cleanup_budget_exhausted"
	case report.CloseError != nil:
		return "advisory_connection_close_failed"
	default:
		return ""
	}
}
