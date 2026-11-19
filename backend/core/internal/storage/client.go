package storage

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// CheckTimeout ограничивает одну проверку бакета: недоступное хранилище не
// должно задерживать ответ /readyz дольше этого срока. Вызывающая сторона
// может задать более короткий срок через context.
const CheckTimeout = 3 * time.Second

// FailureKind — категория отказа хранилища. Значение пригодно для внутренней
// диагностики; наружу выводится только безопасное описание из Error().
type FailureKind string

const (
	// FailureNotFound — бакета нет; Core API его не создаёт.
	FailureNotFound FailureKind = "not_found"
	// FailureAccessDenied — хранилище отклонило учётные данные или доступ.
	FailureAccessDenied FailureKind = "access_denied"
	// FailureUnavailable — сетевой отказ, 5xx или иной ответ сервера.
	FailureUnavailable FailureKind = "unavailable"
	// FailureCanceled — операция отменена вызывающей стороной.
	FailureCanceled FailureKind = "canceled"
	// FailureTimeout — истёк срок проверки.
	FailureTimeout FailureKind = "timeout"
)

// Error — безопасное описание отказа. Причина сохраняется для errors.Is и
// errors.As, но её текст не выводится: SDK включает в него адрес запроса,
// а сообщения сервера могут содержать данные аутентификации.
type Error struct {
	Kind FailureKind
	err  error
}

// Error возвращает описание без endpoint, ключей и исходного URL.
func (e *Error) Error() string {
	switch e.Kind {
	case FailureNotFound:
		return "бакет не найден"
	case FailureAccessDenied:
		return "доступ к бакету отклонён"
	case FailureCanceled:
		return "проверка бакета отменена"
	case FailureTimeout:
		return "истёк срок проверки бакета"
	default:
		return "хранилище недоступно"
	}
}

// Unwrap даёт доступ к исходной причине без её вывода в текст ошибки.
func (e *Error) Unwrap() error {
	return e.err
}

// Client — S3-клиент Core API с адресацией по пути.
type Client struct {
	s3client *s3.Client
	bucket   string
}

// New создаёт клиент по проверенной конфигурации. Клиент не выполняет
// сетевых вызовов: доступность проверяется отдельной операцией.
func New(cfg Config) (*Client, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}

	awsConfig := aws.Config{
		Region:      cfg.Region,
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
	}
	client := s3.NewFromConfig(awsConfig, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(cfg.Endpoint)
		options.UsePathStyle = true
		// Гибкие контрольные суммы по умолчанию принимают не все
		// S3-совместимые серверы, поэтому они вычисляются только когда
		// этого требует операция (ADR 0004).
		options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		options.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})

	return &Client{s3client: client, bucket: cfg.Bucket}, nil
}

// CheckBucket подтверждает, что бакет существует и доступен учётным данным
// из конфигурации. Операция только читает состояние: бакет не создаётся и не
// изменяется.
func (c *Client) CheckBucket(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()

	if _, err := c.s3client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(c.bucket)}); err != nil {
		return classify(ctx, err)
	}
	return nil
}

// classify сводит ответы SDK к категориям отказа. Сначала учитывается ответ
// сервера, затем отмена и срок: отмена во время получения ответа не должна
// выглядеть как недоступность хранилища.
func classify(ctx context.Context, err error) error {
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) {
		switch responseErr.HTTPStatusCode() {
		case http.StatusNotFound:
			return &Error{Kind: FailureNotFound, err: err}
		case http.StatusUnauthorized, http.StatusForbidden:
			return &Error{Kind: FailureAccessDenied, err: err}
		}
	}

	var notFound *types.NotFound
	if errors.As(err, &notFound) {
		return &Error{Kind: FailureNotFound, err: err}
	}

	switch {
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled):
		return &Error{Kind: FailureCanceled, err: err}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &Error{Kind: FailureTimeout, err: err}
	}

	return &Error{Kind: FailureUnavailable, err: err}
}
