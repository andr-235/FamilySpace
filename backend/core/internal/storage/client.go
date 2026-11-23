package storage

import (
	"context"
	"errors"
	"io"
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
	// FailureInvalid — операция вызвана с некорректным ключом или телом.
	FailureInvalid FailureKind = "invalid"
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
	case FailureInvalid:
		return "некорректный объект хранилища"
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

// Object — прочитанный объект хранилища. Body закрывает вызывающая сторона.
// Size равен -1, если сервер не сообщил размер.
type Object struct {
	Body     io.ReadCloser
	Size     int64
	MimeType string
}

// PutObject загружает объект целиком. Ключ задаётся вызывающей стороной и не
// содержит пользовательских секретов; contentType может быть пустым.
func (c *Client) PutObject(ctx context.Context, key string, body io.Reader,
	size int64, contentType string,
) error {
	if key == "" || body == nil || size < 0 {
		return &Error{Kind: FailureInvalid}
	}

	input := &s3.PutObjectInput{
		Bucket:        aws.String(c.bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
	}
	if contentType != "" {
		input.ContentType = aws.String(contentType)
	}
	if _, err := c.s3client.PutObject(ctx, input); err != nil {
		return classify(ctx, err)
	}
	return nil
}

// GetObject открывает объект для чтения. Отсутствующий объект возвращает
// Error с FailureNotFound; текст ошибки не содержит ключа и endpoint.
func (c *Client) GetObject(ctx context.Context, key string) (Object, error) {
	if key == "" {
		return Object{}, &Error{Kind: FailureInvalid}
	}

	output, err := c.s3client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return Object{}, classify(ctx, err)
	}

	object := Object{Body: output.Body, Size: -1, MimeType: aws.ToString(output.ContentType)}
	if output.ContentLength != nil {
		object.Size = *output.ContentLength
	}
	return object, nil
}

// ObjectInfo — запись перечисления бакета. Значения пригодны для сверки
// ключей и диагностики; содержимое объекта не читается.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// ListObjects перечисляет объекты под заданным префиксом, следуя страницам
// ListObjectsV2. Пустой префикс отклоняется: сверка обязана быть ограничена
// явно названным пространством ключей, а не всем бакетом.
func (c *Client) ListObjects(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	if prefix == "" {
		return nil, &Error{Kind: FailureInvalid}
	}

	paginator := s3.NewListObjectsV2Paginator(c.s3client, &s3.ListObjectsV2Input{
		Bucket: aws.String(c.bucket),
		Prefix: aws.String(prefix),
	})
	items := make([]ObjectInfo, 0, 16)
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, classify(ctx, err)
		}
		for _, object := range page.Contents {
			item := ObjectInfo{Key: aws.ToString(object.Key), Size: aws.ToInt64(object.Size)}
			if object.LastModified != nil {
				item.LastModified = object.LastModified.UTC()
			}
			items = append(items, item)
		}
	}
	return items, nil
}

// DeleteObject удаляет объект. Отсутствующий объект также считается успехом:
// очистка обязана продолжаться после частично выполненного удаления.
func (c *Client) DeleteObject(ctx context.Context, key string) error {
	if key == "" {
		return &Error{Kind: FailureInvalid}
	}
	if _, err := c.s3client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	}); err != nil {
		if IsNotFound(err) {
			return nil
		}
		return classify(ctx, err)
	}
	return nil
}

// IsNotFound сообщает, что хранилище ответило отсутствием бакета или объекта.
func IsNotFound(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Kind == FailureNotFound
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
