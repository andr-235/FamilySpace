package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type retryablePGError struct{}

func (retryablePGError) Error() string     { return "временная ошибка pgx" }
func (retryablePGError) SafeToRetry() bool { return true }

type s3HTTPError struct{ status int }

func (e s3HTTPError) Error() string       { return "ошибка S3" }
func (e s3HTTPError) HTTPStatusCode() int { return e.status }

type s3CodeError struct{ code string }

func (e s3CodeError) Error() string     { return "ошибка S3" }
func (e s3CodeError) ErrorCode() string { return e.code }

type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "таймаут сети" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

func TestClassifyFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want failureClass
	}{
		{"nil", nil, failureNone},
		{"прямая отмена", context.Canceled, failureTransient},
		{"обёрнутая отмена", fmt.Errorf("шаг: %w", context.Canceled), failureTransient},
		{"прямой timeout", context.DeadlineExceeded, failureTimeout},
		{"обёрнутый timeout", fmt.Errorf("шаг: %w", context.DeadlineExceeded), failureTimeout},
		{"SQLSTATE 08", &pgconn.PgError{Code: "08006"}, failureTransient},
		{"SQLSTATE 53", &pgconn.PgError{Code: "53300"}, failureTransient},
		{"временная ошибка pgx", retryablePGError{}, failureTransient},
		{"ошибка соединения pgx", &pgconn.ConnectError{}, failureTransient},
		{"S3 HTTP 503", s3HTTPError{status: 503}, failureTransient},
		{"S3 HTTP 429", s3HTTPError{status: 429}, failureTransient},
		{"S3 SlowDown", s3CodeError{code: "SlowDown"}, failureTransient},
		{"сетевой timeout", timeoutNetError{}, failureTransient},
		{"постоянные данные", errPermanentData, failurePermanent},
		{"обёрнутые постоянные данные", fmt.Errorf("шаг: %w", errPermanentData), failurePermanent},
		{"неизвестная ошибка", errors.New("неизвестно"), failureUnknown},
		{"ошибка блокировок", markLockManagement(errors.New("unlock")), failureLock},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyFailure(test.err); got != test.want {
				t.Fatalf("classifyFailure(%v) = %v, ожидалось %v", test.err, got, test.want)
			}
		})
	}
}

func TestClassifyPassFailurePriorities(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		parentErr error
		passErr   error
		err       error
		want      failureClass
	}{
		{
			name:      "отмена родителя важнее timeout",
			parentErr: context.Canceled,
			passErr:   context.DeadlineExceeded,
			err:       context.DeadlineExceeded,
			want:      failureCancelled,
		},
		{
			// Завершение родителя по собственному deadline — такая же
			// невозможность продолжить работу, как и отмена (утверждено
			// владельцем 2026-12-03).
			name:      "собственный deadline родителя",
			parentErr: context.DeadlineExceeded,
			passErr:   context.DeadlineExceeded,
			err:       context.DeadlineExceeded,
			want:      failureCancelled,
		},
		{
			name:    "истёк PassTimeout",
			passErr: context.DeadlineExceeded,
			err:     errors.New("шаг"),
			want:    failureTimeout,
		},
		{
			name: "собственный deadline операции",
			err:  context.DeadlineExceeded,
			want: failureTransient,
		},
		{
			// context.Canceled без снимка родительского контекста не доказывает
			// отмену прохода: это локальная отмена операции, повторяемая ошибка.
			name: "локальная отмена операции",
			err:  context.Canceled,
			want: failureTransient,
		},
		{
			name: "временная ошибка PostgreSQL",
			err:  &pgconn.PgError{Code: "08006"},
			want: failureTransient,
		},
		{
			name: "нет ошибки",
			want: failureNone,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyPassFailure(test.parentErr, test.passErr, test.err); got != test.want {
				t.Fatalf("classifyPassFailure = %v, ожидалось %v", got, test.want)
			}
		})
	}
}

func TestUnavailablePreservesSafeCauses(t *testing.T) {
	t.Parallel()

	permanent := permanentData("ключ вне пространства")
	lock := markLockManagement(errors.New("unlock"))

	tests := []struct {
		name string
		err  error
		want error
	}{
		{"отмена", context.Canceled, context.Canceled},
		{"timeout", context.DeadlineExceeded, context.DeadlineExceeded},
		{"постоянные данные", permanent, errPermanentData},
		{"блокировки", lock, errLockManagement},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := unavailable(test.err)
			if !errors.Is(got, ErrUnavailable) {
				t.Fatalf("unavailable(%v) = %v, ожидалась ErrUnavailable", test.err, got)
			}
			if !errors.Is(got, test.want) {
				t.Fatalf("unavailable(%v) = %v, потеряна причина %v", test.err, got, test.want)
			}
		})
	}
}

func TestUnavailableDoesNotLeakPostgresMessage(t *testing.T) {
	t.Parallel()

	secret := "синтетический-секрет"
	got := unavailable(&pgconn.PgError{Code: "08006", Message: secret})
	if !errors.Is(got, ErrUnavailable) {
		t.Fatalf("unavailable = %v, ожидалась ErrUnavailable", got)
	}
	if strings.Contains(got.Error(), secret) {
		t.Fatalf("текст ошибки содержит сообщение PostgreSQL: %q", got.Error())
	}
}

func TestUnavailablePreservesPostgresSQLSTATE(t *testing.T) {
	t.Parallel()

	const (
		secretMessage = "синтетическое-сообщение"
		secretDetail  = "синтетическая-деталь"
		secretHint    = "синтетическая-подсказка"
		secretWhere   = "синтетическое-место"
		secretQuery   = "синтетический-запрос"
		secretSchema  = "синтетическая-схема"
		secretTable   = "синтетическая-таблица"
		secretRoutine = "синтетическая-функция"
	)
	markers := []string{
		secretMessage, secretDetail, secretHint, secretWhere,
		secretQuery, secretSchema, secretTable, secretRoutine,
	}

	tests := []struct {
		name string
		code string
	}{
		{"SQLSTATE класса 08", "08006"},
		{"SQLSTATE класса 53", "53300"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			original := &pgconn.PgError{
				Severity:       "ERROR",
				Code:           test.code,
				Message:        secretMessage,
				Detail:         secretDetail,
				Hint:           secretHint,
				Where:          secretWhere,
				InternalQuery:  secretQuery,
				SchemaName:     secretSchema,
				TableName:      secretTable,
				ConstraintName: secretTable,
				Routine:        secretRoutine,
			}
			got := unavailable(original)

			if !errors.Is(got, ErrUnavailable) {
				t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", got)
			}
			var recovered *pgconn.PgError
			if !errors.As(got, &recovered) {
				t.Fatalf("типизированная причина PostgreSQL потеряна: %v", got)
			}
			if recovered != original {
				t.Fatal("errors.As вернул не исходный PgError")
			}
			if recovered.Code != test.code {
				t.Fatalf("SQLSTATE = %q, ожидался %q", recovered.Code, test.code)
			}
			if class := classifyFailure(got); class != failureTransient {
				t.Fatalf("classifyFailure = %v, ожидалась временная ошибка", class)
			}
			if !strings.Contains(got.Error(), test.code) {
				t.Fatalf("безопасное сообщение не содержит SQLSTATE %q: %q", test.code, got.Error())
			}
			for _, marker := range markers {
				if strings.Contains(got.Error(), marker) {
					t.Fatalf("текст ошибки раскрывает поле PostgreSQL %q: %q", marker, got.Error())
				}
			}
		})
	}
}

func TestUnavailablePreservesConnectError(t *testing.T) {
	t.Parallel()

	secret := "синтетический-connect-секрет"
	cause := &pgconn.ConnectError{Config: &pgconn.Config{
		User:     secret,
		Database: secret,
		Password: secret,
	}}
	got := unavailable(cause)

	if !errors.Is(got, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", got)
	}
	var recovered *pgconn.ConnectError
	if !errors.As(got, &recovered) || recovered != cause {
		t.Fatal("типизированная причина connect error потеряна")
	}
	if class := classifyFailure(got); class != failureTransient {
		t.Fatalf("classifyFailure = %v, ожидалась временная ошибка", class)
	}
	if strings.Contains(got.Error(), secret) {
		t.Fatalf("текст ошибки раскрывает параметры соединения: %q", got.Error())
	}
}

func TestUnavailablePreservesSafeToRetry(t *testing.T) {
	t.Parallel()

	got := unavailable(retryablePGError{})
	if !errors.Is(got, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", got)
	}
	var retryable interface{ SafeToRetry() bool }
	if !errors.As(got, &retryable) || !retryable.SafeToRetry() {
		t.Fatal("признак SafeToRetry потерян")
	}
	if class := classifyFailure(got); class != failureTransient {
		t.Fatalf("classifyFailure = %v, ожидалась временная ошибка", class)
	}
}

func TestUnavailablePreservesLockManagementAndTypedCause(t *testing.T) {
	t.Parallel()

	secret := "синтетический-секрет-блокировки"
	got := unavailable(markLockManagement(&pgconn.PgError{
		Code:    "08006",
		Message: secret,
		Detail:  secret,
	}))

	if !errors.Is(got, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", got)
	}
	if !errors.Is(got, errLockManagement) {
		t.Fatalf("ошибка = %v, потеряна причина управления блокировками", got)
	}
	var recovered *pgconn.PgError
	if !errors.As(got, &recovered) || recovered.Code != "08006" {
		t.Fatal("типизированная причина PostgreSQL потеряна при ошибке блокировки")
	}
	if class := classifyFailure(got); class != failureLock {
		t.Fatalf("classifyFailure = %v, ожидалась ошибка блокировок", class)
	}
	if strings.Contains(got.Error(), secret) {
		t.Fatalf("текст ошибки раскрывает сообщение PostgreSQL: %q", got.Error())
	}
}

func TestTypedPostgresSurvivesToPassClassifier(t *testing.T) {
	t.Parallel()

	wrapped := unavailable(&pgconn.PgError{Code: "08006", Message: "синтетический-секрет"})
	facts := passFacts{}
	facts.recordError(wrapped)

	if facts.firstClass != failureTransient {
		t.Fatalf("класс первой ошибки = %v, ожидалась временная ошибка", facts.firstClass)
	}
	var recovered *pgconn.PgError
	if !errors.As(facts.firstErr, &recovered) || recovered.Code != "08006" {
		t.Fatal("типизированная причина не дошла до классификатора прохода")
	}
}

func TestStorageUnavailablePreservesTypedCauseWithoutText(t *testing.T) {
	t.Parallel()

	got := storageUnavailable(s3HTTPError{status: 503}, "перечисление объектов не выполнено")
	if !errors.Is(got, ErrUnavailable) {
		t.Fatalf("storageUnavailable = %v, ожидалась ErrUnavailable", got)
	}
	if class := classifyFailure(got); class != failureTransient {
		t.Fatalf("classifyFailure = %v, ожидалась временная ошибка", class)
	}
	var statusCoder interface{ HTTPStatusCode() int }
	if !errors.As(got, &statusCoder) || statusCoder.HTTPStatusCode() != 503 {
		t.Fatalf("типизированная причина S3 потеряна: %v", got)
	}
	if strings.Contains(got.Error(), "ошибка S3") {
		t.Fatalf("текст причины S3 попал в сообщение: %q", got.Error())
	}
}
