package storage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func newTestConfig(endpoint, bucket string) Config {
	return Config{
		Endpoint:  endpoint,
		Region:    "us-east-1",
		AccessKey: testAccessKey,
		SecretKey: testSecretKey,
		Bucket:    bucket,
	}
}

// TestNewAppliesS3Options проверяет маппинг конфигурации в параметры SDK.
func TestNewAppliesS3Options(t *testing.T) {
	t.Parallel()

	cfg := newTestConfig("http://storage:8333", "familyspace-media")
	client, err := New(cfg)
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}

	options := client.s3client.Options()
	if options.BaseEndpoint == nil || *options.BaseEndpoint != cfg.Endpoint {
		t.Fatalf("BaseEndpoint не совпадает с конфигурацией: %v", options.BaseEndpoint)
	}
	if !options.UsePathStyle {
		t.Fatal("UsePathStyle должен быть включён для S3-совместимого сервера")
	}
	if options.Region != cfg.Region {
		t.Fatalf("регион %q не совпадает с конфигурацией %q", options.Region, cfg.Region)
	}
	if options.RequestChecksumCalculation != aws.RequestChecksumCalculationWhenRequired {
		t.Fatalf("RequestChecksumCalculation = %v, ожидался WhenRequired", options.RequestChecksumCalculation)
	}
	if options.ResponseChecksumValidation != aws.ResponseChecksumValidationWhenRequired {
		t.Fatalf("ResponseChecksumValidation = %v, ожидался WhenRequired", options.ResponseChecksumValidation)
	}
}

func TestNewRejectsIncompleteConfig(t *testing.T) {
	t.Parallel()

	_, err := New(Config{})
	if err == nil {
		t.Fatal("New() принял пустую конфигурацию")
	}
	if !strings.Contains(err.Error(), "S3_ENDPOINT") {
		t.Fatalf("ошибка не называет параметр: %q", err)
	}
}

// requestLog фиксирует запросы, полученные тестовым сервером.
type requestLog struct {
	mu      sync.Mutex
	methods []string
	path    string
	auth    string
}

func (l *requestLog) record(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.methods = append(l.methods, r.Method)
	l.path = r.URL.Path
	l.auth = r.Header.Get("Authorization")
}

func (l *requestLog) snapshot() ([]string, string, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.methods...), l.path, l.auth
}

// TestCheckBucketSuccess проверяет реальный HTTP-обмен: path-style адрес,
// подпись учётными данными из конфигурации и отсутствие посторонних запросов.
func TestCheckBucketSuccess(t *testing.T) {
	t.Parallel()

	log := &requestLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := New(newTestConfig(srv.URL, "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}
	if err := client.CheckBucket(context.Background()); err != nil {
		t.Fatalf("CheckBucket() вернул ошибку для доступного бакета: %v", err)
	}

	methods, path, auth := log.snapshot()
	if len(methods) != 1 || methods[0] != http.MethodHead {
		t.Fatalf("ожидался единственный HeadBucket, получено %v", methods)
	}
	if path != "/familyspace-media" {
		t.Fatalf("бакет должен адресоваться по пути, получено %q", path)
	}
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256") {
		t.Fatalf("запрос не подписан: %q", auth)
	}
	if !strings.Contains(auth, "Credential="+testAccessKey+"/") {
		t.Fatalf("подпись не содержит ключ доступа из конфигурации: %q", auth)
	}
	if strings.Contains(auth, testSecretKey) {
		t.Fatalf("запрос содержит секретный ключ: %q", auth)
	}
}

func TestCheckBucketNotFound(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>no such bucket</Message></Error>`))
	}))
	defer srv.Close()

	client, err := New(newTestConfig(srv.URL, "familyspace-missing"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}

	checkErr := client.CheckBucket(context.Background())
	if checkErr == nil {
		t.Fatal("CheckBucket() не вернул ошибку для отсутствующего бакета")
	}
	assertFailureKind(t, checkErr, FailureNotFound)
	assertNoSecrets(t, checkErr.Error(), srv.URL)
}

func TestCheckBucketAccessDenied(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>access denied</Message></Error>`))
	}))
	defer srv.Close()

	client, err := New(newTestConfig(srv.URL, "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}

	checkErr := client.CheckBucket(context.Background())
	if checkErr == nil {
		t.Fatal("CheckBucket() не вернул ошибку при отказе в доступе")
	}
	assertFailureKind(t, checkErr, FailureAccessDenied)
	assertNoSecrets(t, checkErr.Error(), srv.URL)
}

// TestListObjectsReadsPages проверяет path-style ListObjectsV2 и разбор
// страниц: сверка удаляет только ключи, которые действительно перечислены.
func TestListObjectsReadsPages(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var prefixes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		prefixes = append(prefixes, r.URL.Query().Get("prefix"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("continuation-token") == "" {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>familyspace-media</Name>
  <Prefix>exports/</Prefix>
  <IsTruncated>true</IsTruncated>
  <NextContinuationToken>next-page</NextContinuationToken>
  <Contents><Key>exports/a.zip</Key><Size>3</Size><LastModified>2026-11-22T10:00:00.000Z</LastModified></Contents>
</ListBucketResult>`))
			return
		}
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>familyspace-media</Name>
  <Prefix>exports/</Prefix>
  <IsTruncated>false</IsTruncated>
  <Contents><Key>exports/b.zip</Key><Size>5</Size><LastModified>2026-11-22T11:00:00.000Z</LastModified></Contents>
</ListBucketResult>`))
	}))
	defer srv.Close()

	client, err := New(newTestConfig(srv.URL, "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}
	items, err := client.ListObjects(context.Background(), "exports/")
	if err != nil {
		t.Fatalf("ListObjects() вернул ошибку: %v", err)
	}
	if len(items) != 2 || items[0].Key != "exports/a.zip" || items[1].Key != "exports/b.zip" {
		t.Fatalf("ListObjects() = %+v", items)
	}
	if items[0].Size != 3 || items[1].Size != 5 {
		t.Fatalf("размеры объектов %+v", items)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prefixes) != 2 || prefixes[0] != "exports/" || prefixes[1] != "exports/" {
		t.Fatalf("префикс запроса = %v", prefixes)
	}
}

func TestListObjectsRejectsEmptyPrefix(t *testing.T) {
	t.Parallel()

	client, err := New(newTestConfig("http://storage:8333", "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}
	if _, err := client.ListObjects(context.Background(), ""); err == nil {
		t.Fatal("ListObjects() принял пустой префикс")
	}
}

// TestCheckBucketUnavailable использует закрытый тестовый сервер: запрос
// завершается транспортной ошибкой, а не ответом S3.
func TestCheckBucketUnavailable(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	endpoint := srv.URL
	srv.Close()

	client, err := New(newTestConfig(endpoint, "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}

	started := time.Now()
	checkErr := client.CheckBucket(context.Background())
	elapsed := time.Since(started)

	if checkErr == nil {
		t.Fatal("CheckBucket() не вернул ошибку для недоступного хранилища")
	}
	assertFailureKind(t, checkErr, FailureUnavailable)
	assertNoSecrets(t, checkErr.Error(), endpoint)
	if elapsed > CheckTimeout {
		t.Fatalf("проверка недоступного хранилища заняла %s при ограничении %s", elapsed, CheckTimeout)
	}
}

func TestCheckBucketHonoursContextCancel(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	client, err := New(newTestConfig(srv.URL, "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	started := time.Now()
	checkErr := client.CheckBucket(ctx)
	elapsed := time.Since(started)

	if checkErr == nil {
		t.Fatal("CheckBucket() не вернул ошибку для отменённого контекста")
	}
	assertFailureKind(t, checkErr, FailureCanceled)
	if elapsed > time.Second {
		t.Fatalf("отмена контекста обработана за %s", elapsed)
	}
}

func TestCheckBucketHonoursTimeout(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	client, err := New(newTestConfig(srv.URL, "familyspace-media"))
	if err != nil {
		t.Fatalf("New() вернул ошибку: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	started := time.Now()
	checkErr := client.CheckBucket(ctx)
	elapsed := time.Since(started)

	if checkErr == nil {
		t.Fatal("CheckBucket() не вернул ошибку по истечении срока")
	}
	assertFailureKind(t, checkErr, FailureTimeout)
	if elapsed > time.Second {
		t.Fatalf("срок проверки истёк, но операция заняла %s", elapsed)
	}
}

// assertFailureKind проверяет категорию отказа, сохранённую для внутренней
// диагностики.
func assertFailureKind(t *testing.T, err error, want FailureKind) {
	t.Helper()

	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("ошибка %q не является *storage.Error", err)
	}
	if failure.Kind != want {
		t.Fatalf("категория отказа %q, ожидалась %q", failure.Kind, want)
	}
	if errors.Unwrap(failure) == nil {
		t.Fatal("исходная причина отказа не сохранена")
	}
}

// assertNoSecrets проверяет, что безопасное сообщение не содержит endpoint и
// ключей доступа.
func assertNoSecrets(t *testing.T, message, endpoint string) {
	t.Helper()

	for _, secret := range []string{testAccessKey, testSecretKey, endpoint, "http://", "https://"} {
		if strings.Contains(message, secret) {
			t.Fatalf("сообщение раскрывает данные запроса: %q", message)
		}
	}
}
