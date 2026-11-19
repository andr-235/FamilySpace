//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/andr-235/familyspace/core/internal/database"
	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	testObjectBody          = "familyspace s3 integration object"
	testObjectMetadataKey   = "fs-test"
	testObjectMetadataValue = "integration"
	// objectOperationTimeout ограничивает одну операцию жизненного цикла.
	objectOperationTimeout = 15 * time.Second
)

// TestStorageObjectLifecycle проверяет через настоящий AWS SDK полный цикл
// объекта в реальном SeaweedFS: Put, Head, Get, отказ анонимному доступу,
// Delete и подтверждение отсутствия после удаления.
func TestStorageObjectLifecycle(t *testing.T) {
	cfg := s3Config(t)

	// Проверка готовности идёт через production-клиент: бакет должен быть
	// создан storage-init до запуска тестов.
	readinessClient, err := storage.New(cfg)
	if err != nil {
		t.Fatalf("storage.New() отклонил корректную конфигурацию: %v", err)
	}
	if err := readinessClient.CheckBucket(context.Background()); err != nil {
		t.Fatalf("бакет %q недоступен до начала теста: %v; сначала выполните docker compose run --rm storage-init", cfg.Bucket, err)
	}

	client := newS3Client(t, cfg)
	key := newTestObjectKey(t)
	cleanupTestObject(t, client, cfg, key)

	body := []byte(testObjectBody + ": " + key)
	ctx, cancel := context.WithTimeout(context.Background(), objectOperationTimeout)
	defer cancel()

	// Ключ должен отсутствовать до записи: тест не перезаписывает чужие объекты.
	if _, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	}); err == nil {
		t.Fatalf("тестовый ключ %q уже существует до PutObject", key)
	} else if !isS3NotFound(err) {
		t.Fatalf("не удалось проверить отсутствие ключа %q до PutObject: %s", key, describeS3Failure(err))
	}

	// PutObject: стандартный S3 API без провайдерских обходов.
	if _, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(cfg.Bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))),
		ContentType:   aws.String("text/plain"),
		Metadata:      map[string]string{testObjectMetadataKey: testObjectMetadataValue},
	}); err != nil {
		t.Fatalf("PutObject %q: %s", key, describeS3Failure(err))
	}

	// HeadObject: размер и метаданные записанного объекта.
	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		t.Fatalf("HeadObject после PutObject %q: %s", key, describeS3Failure(err))
	}
	if head.ContentLength == nil {
		t.Fatalf("HeadObject %q не вернул размер объекта", key)
	}
	if got := *head.ContentLength; got != int64(len(body)) {
		t.Fatalf("HeadObject %q: размер %d, ожидался %d", key, got, len(body))
	}
	if got := head.Metadata[testObjectMetadataKey]; got != testObjectMetadataValue {
		t.Fatalf("HeadObject %q: метаданные %s=%q, ожидалось %q", key, testObjectMetadataKey, got, testObjectMetadataValue)
	}

	// GetObject: содержимое сравнивается побайтово, тело закрывается.
	get, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		t.Fatalf("GetObject %q: %s", key, describeS3Failure(err))
	}
	received, readErr := io.ReadAll(get.Body)
	closeErr := get.Body.Close()
	if readErr != nil {
		t.Fatalf("GetObject %q: чтение тела: %s", key, describeS3Failure(readErr))
	}
	if closeErr != nil {
		t.Fatalf("GetObject %q: закрытие тела: %s", key, describeS3Failure(closeErr))
	}
	if !bytes.Equal(received, body) {
		t.Fatalf("GetObject %q вернул %d байт, ожидалось %d; содержимое не совпадает", key, len(received), len(body))
	}

	// Анонимный GET существующего объекта: без Authorization и подписи.
	status, anonymousBody := anonymousGet(t, "GET объекта", s3ObjectURL(t, cfg, key))
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("анонимный GET объекта %q вернул %d, ожидался 401 или 403", key, status)
	}
	if bytes.Contains(anonymousBody, body) {
		t.Fatalf("анонимный GET объекта %q раскрыл содержимое", key)
	}

	// Анонимный список приватного бакета.
	status, anonymousBody = anonymousGet(t, "LIST бакета", s3BucketURL(t, cfg, "list-type=2"))
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("анонимный LIST бакета %q вернул %d, ожидался 401 или 403", cfg.Bucket, status)
	}
	if bytes.Contains(anonymousBody, []byte(key)) {
		t.Fatalf("анонимный LIST бакета %q раскрыл тестовый ключ", cfg.Bucket)
	}

	// DeleteObject: удаляется только созданный тестом ключ.
	if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	}); err != nil {
		t.Fatalf("DeleteObject %q: %s", key, describeS3Failure(err))
	}

	// Успешный DeleteObject не считается доказательством: проверяется HeadObject.
	if _, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	}); err == nil {
		t.Fatalf("HeadObject после DeleteObject: объект %q всё ещё существует", key)
	} else if !isS3NotFound(err) {
		t.Fatalf("HeadObject после DeleteObject: ожидался 404, получено %s", describeS3Failure(err))
	}

	t.Logf("S3 lifecycle: bucket=%s key=%s bytes=%d; анонимные GET и LIST отклонены", cfg.Bucket, key, len(body))
}

// TestTestObjectCleanupKeepsNeighbour проверяет, что очистка удаляет только
// собственный ключ теста и не затрагивает соседний объект.
func TestTestObjectCleanupKeepsNeighbour(t *testing.T) {
	cfg := s3Config(t)
	client := newS3Client(t, cfg)

	own := newTestObjectKey(t)
	neighbour := newTestObjectKey(t)
	if own == neighbour {
		t.Fatalf("сгенерированы одинаковые тестовые ключи %q", own)
	}
	cleanupTestObject(t, client, cfg, own)
	cleanupTestObject(t, client, cfg, neighbour)

	ctx, cancel := context.WithTimeout(context.Background(), objectOperationTimeout)
	defer cancel()

	for _, key := range []string{own, neighbour} {
		if _, err := client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(cfg.Bucket),
			Key:           aws.String(key),
			Body:          bytes.NewReader([]byte(testObjectBody)),
			ContentLength: aws.Int64(int64(len(testObjectBody))),
			ContentType:   aws.String("text/plain"),
		}); err != nil {
			t.Fatalf("PutObject %q: %s", key, describeS3Failure(err))
		}
	}

	deleteTestObject(t, client, cfg, own)

	if _, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(own),
	}); err == nil {
		t.Fatalf("собственный ключ %q остался после очистки", own)
	} else if !isS3NotFound(err) {
		t.Fatalf("собственный ключ %q: ожидался 404 после очистки, получено %s", own, describeS3Failure(err))
	}

	if _, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(neighbour),
	}); err != nil {
		t.Fatalf("соседний объект %q пострадал при очистке: %s", neighbour, describeS3Failure(err))
	}

	t.Logf("очистка удалила только %q; соседний %q сохранён", own, neighbour)
}

// TestMissingBucketReadiness проверяет фактический HTTP-контракт Core API при
// отсутствующем бакете: PostgreSQL доступна, хранилище — нет.
func TestMissingBucketReadiness(t *testing.T) {
	baseDSN := coreDSN(t)
	guard := connect(t, baseDSN)
	requireCoreRole(t, guard)

	cfg := s3Config(t)
	missing := cfg
	missing.Bucket = "familyspace-missing-" + randomSuffix(t)

	missingClient, err := storage.New(missing)
	if err != nil {
		t.Fatalf("storage.New() для отсутствующего бакета: %v", err)
	}

	// Реальный HeadBucket должен вернуть именно отсутствие бакета.
	checkErr := missingClient.CheckBucket(context.Background())
	if checkErr == nil {
		t.Fatalf("HeadBucket отсутствующего бакета %q не вернул ошибку", missing.Bucket)
	}
	var failure *storage.Error
	if !errors.As(checkErr, &failure) || failure.Kind != storage.FailureNotFound {
		t.Fatalf("HeadBucket отсутствующего бакета: ожидалась категория not_found, получено %s", describeS3Failure(checkErr))
	}
	t.Logf("HeadBucket отсутствующего бакета %q: %s", missing.Bucket, checkErr.Error())

	db, err := database.Open(baseDSN)
	if err != nil {
		t.Fatalf("database.Open() отклонил корректную строку подключения: %s", sanitized(err, baseDSN))
	}
	t.Cleanup(db.Close)

	logs := &syncBuffer{}
	server := httptest.NewServer(httpapi.NewHandler(httpapi.Deps{
		Info: httpapi.Info{Service: "core-api", Version: "integration", Commit: "test"},
		Checker: health.NewChecker(
			health.Check{Name: "database", Probe: db.Check},
			health.Check{Name: "storage", Probe: missingClient.CheckBucket},
		),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}))
	t.Cleanup(server.Close)

	client := &http.Client{Timeout: 10 * time.Second}

	readyBody := getWithStatus(t, client, server.URL+"/readyz", http.StatusServiceUnavailable)
	assertReadyDocument(t, readyBody, health.StatusDegraded, map[string]string{
		"database": health.CheckOK,
		"storage":  health.CheckFailed,
	})

	statusBody := getWithStatus(t, client, server.URL+"/v1/status", http.StatusServiceUnavailable)
	assertStatusDocument(t, statusBody, health.StatusDegraded, map[string]string{
		"database": health.CheckOK,
		"storage":  health.CheckFailed,
	})

	healthBody := getWithStatus(t, client, server.URL+"/healthz", http.StatusOK)
	if !isAlive(t, healthBody) {
		t.Fatalf("/healthz при отсутствующем бакете вернул %s", healthBody)
	}

	for _, body := range [][]byte{readyBody, statusBody, healthBody} {
		assertNoSecrets(t, "HTTP-ответ", string(body), baseDSN)
		assertNoS3Secrets(t, "HTTP-ответ", string(body), cfg)
	}
	assertNoSecrets(t, "журнал HTTP-сервера", logs.String(), baseDSN)
	assertNoS3Secrets(t, "журнал HTTP-сервера", logs.String(), cfg)

	// Отсутствующий бакет не создаётся ни клиентом, ни обработчиком.
	afterErr := missingClient.CheckBucket(context.Background())
	if afterErr == nil {
		t.Fatalf("отсутствующий бакет %q появился после проверки готовности", missing.Bucket)
	}
	if !errors.As(afterErr, &failure) || failure.Kind != storage.FailureNotFound {
		t.Fatalf("повторный HeadBucket отсутствующего бакета: ожидалась категория not_found, получено %s", describeS3Failure(afterErr))
	}

	t.Logf("HTTP 503: database=ok storage=failed; бакет %q не создан", missing.Bucket)
}
