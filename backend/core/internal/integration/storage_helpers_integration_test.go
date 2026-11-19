//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	// testObjectPrefix отделяет объекты теста от рабочих данных бакета.
	testObjectPrefix = "fs_it/object-"
	// anonymousTimeout ограничивает неподписанный HTTP-запрос к S3.
	anonymousTimeout = 10 * time.Second
)

var testObjectKeyPattern = regexp.MustCompile(`^fs_it/object-[0-9a-f]{16}$`)

// s3Config читает проверенную конфигурацию хранилища из окружения. Отсутствие
// любого параметра — ошибка теста, а не пропуск: S3-проверки не должны
// «проходить» без реального хранилища.
func s3Config(t *testing.T) storage.Config {
	t.Helper()

	cfg, err := storage.LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("конфигурация S3 недоступна: %v; запуск: docker compose run --rm core-integration-test", err)
	}
	return cfg
}

// newS3Client собирает AWS SDK-клиент для операций с объектами.
//
// Параметры совпадают с storage.New (ADR 0004): endpoint из конфигурации,
// path-style, статические учётные данные и контрольные суммы WhenRequired.
// Production-клиент намеренно предоставляет только проверку готовности,
// поэтому тест строит клиент с теми же опциями; их совпадение проверяет
// unit-тест storage.TestNewAppliesS3Options.
func newS3Client(t *testing.T, cfg storage.Config) *s3.Client {
	t.Helper()

	return s3.NewFromConfig(aws.Config{
		Region:      cfg.Region,
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
	}, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(cfg.Endpoint)
		options.UsePathStyle = true
		options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		options.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
}

// newTestObjectKey возвращает уникальный ключ с криптографическим суффиксом
// под тестовым префиксом.
func newTestObjectKey(t *testing.T) string {
	t.Helper()

	key := testObjectPrefix + randomSuffix(t)
	if !testObjectKeyPattern.MatchString(key) {
		t.Fatalf("сгенерирован некорректный тестовый ключ %q", key)
	}
	return key
}

// cleanupTestObject удаляет только собственный ключ теста и подтверждает
// удаление. Массовая очистка префикса и удаление бакета не выполняются.
func cleanupTestObject(t *testing.T, client *s3.Client, cfg storage.Config, key string) {
	t.Cleanup(func() {
		deleteTestObject(t, client, cfg, key)
	})
}

// deleteTestObject удаляет ровно один ключ, созданный тестом. Проверка шаблона
// защищает от случайного удаления рабочего объекта.
func deleteTestObject(t *testing.T, client *s3.Client, cfg storage.Config, key string) {
	t.Helper()

	if !testObjectKeyPattern.MatchString(key) {
		t.Errorf("очистка: отказ от удаления ключа %q: ключ не соответствует тестовому шаблону", key)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()

	_, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isS3NotFound(err) {
			return
		}
		t.Errorf("очистка: не удалось проверить ключ %q: %s", key, describeS3Failure(err))
		return
	}

	if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	}); err != nil {
		t.Errorf("очистка: не удалось удалить ключ %q: %s", key, describeS3Failure(err))
		return
	}

	if _, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	}); err == nil {
		t.Errorf("очистка: ключ %q остался после DeleteObject", key)
	} else if !isS3NotFound(err) {
		t.Errorf("очистка: не удалось подтвердить удаление ключа %q: %s", key, describeS3Failure(err))
	}
}

// isS3NotFound отличает отсутствие объекта или бакета от прочих отказов.
func isS3NotFound(err error) bool {
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) && responseErr.HTTPStatusCode() == http.StatusNotFound {
		return true
	}
	var notFound *types.NotFound
	return errors.As(err, &notFound)
}

// describeS3Failure сводит ошибку SDK к безопасной категории: URL запроса,
// endpoint и данные подписи в отчёт не попадают.
func describeS3Failure(err error) string {
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) {
		return fmt.Sprintf("HTTP %d", responseErr.HTTPStatusCode())
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "истёк срок операции"
	case errors.Is(err, context.Canceled):
		return "операция отменена"
	default:
		return "нет ответа S3"
	}
}

// s3ObjectURL собирает path-style адрес объекта для неподписанного запроса.
func s3ObjectURL(t *testing.T, cfg storage.Config, key string) string {
	t.Helper()

	base, err := url.Parse(cfg.Endpoint)
	if err != nil {
		t.Fatalf("S3_ENDPOINT не разбирается как URL (значение не выводится)")
	}
	base.Path = strings.TrimSuffix(base.Path, "/") + "/" + cfg.Bucket + "/" + key
	base.RawQuery = ""
	base.Fragment = ""
	return base.String()
}

// s3BucketURL собирает path-style адрес бакета с параметрами запроса.
func s3BucketURL(t *testing.T, cfg storage.Config, query string) string {
	t.Helper()

	base, err := url.Parse(cfg.Endpoint)
	if err != nil {
		t.Fatalf("S3_ENDPOINT не разбирается как URL (значение не выводится)")
	}
	base.Path = strings.TrimSuffix(base.Path, "/") + "/" + cfg.Bucket
	base.RawQuery = query
	base.Fragment = ""
	return base.String()
}

// anonymousGet выполняет запрос без Authorization и без подписи SigV4.
func anonymousGet(t *testing.T, label, rawURL string) (int, []byte) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), anonymousTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("анонимный запрос %s не подготовлен: %v", label, err)
	}
	if authorization := request.Header.Get("Authorization"); authorization != "" {
		t.Fatalf("анонимный запрос %s содержит Authorization", label)
	}

	response, err := (&http.Client{Timeout: anonymousTimeout}).Do(request)
	if err != nil {
		t.Fatalf("анонимный запрос %s не выполнен: %v", label, err)
	}
	defer func() {
		_ = response.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		t.Fatalf("анонимный запрос %s: чтение тела: %v", label, err)
	}
	return response.StatusCode, body
}

// assertNoS3Secrets проверяет, что текст не содержит endpoint и ключей S3.
func assertNoS3Secrets(t *testing.T, label, text string, cfg storage.Config) {
	t.Helper()

	for _, secret := range []string{cfg.Endpoint, cfg.AccessKey, cfg.SecretKey, "AWS4-HMAC-SHA256"} {
		if secret == "" {
			continue
		}
		if strings.Contains(text, secret) {
			t.Errorf("%s содержит S3 endpoint или учётные данные", label)
			return
		}
	}
}
