package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	testDatabaseDSN = "postgres://familyspace_core:local-only-db-password@postgres:5432/familyspace?sslmode=disable"
	testAccessKey   = "local-only-access-key"
	testSecretKey   = "local-only-secret-key"
)

func serveEnv() map[string]string {
	return map[string]string{
		"CORE_DATABASE_DSN": testDatabaseDSN,
		"S3_ENDPOINT":       "http://storage:8333",
		"S3_REGION":         "us-east-1",
		"S3_ACCESS_KEY":     testAccessKey,
		"S3_SECRET_KEY":     testSecretKey,
		"S3_BUCKET":         "familyspace-media",
	}
}

func envGetter(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

// TestLoadServeConfig проверяет, что подкоманда serve требует базу и все пять
// S3-параметров, а сообщение называет отсутствующий параметр без значения.
func TestLoadServeConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		remove  string
		wantErr string
	}{
		{name: "полная конфигурация"},
		{name: "без строки подключения", remove: "CORE_DATABASE_DSN", wantErr: "CORE_DATABASE_DSN"},
		{name: "без S3_ENDPOINT", remove: "S3_ENDPOINT", wantErr: "S3_ENDPOINT"},
		{name: "без S3_REGION", remove: "S3_REGION", wantErr: "S3_REGION"},
		{name: "без S3_ACCESS_KEY", remove: "S3_ACCESS_KEY", wantErr: "S3_ACCESS_KEY"},
		{name: "без S3_SECRET_KEY", remove: "S3_SECRET_KEY", wantErr: "S3_SECRET_KEY"},
		{name: "без S3_BUCKET", remove: "S3_BUCKET", wantErr: "S3_BUCKET"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			env := serveEnv()
			if test.remove != "" {
				delete(env, test.remove)
			}

			dbConfig, storageConfig, err := loadServeConfig(envGetter(env))
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("loadServeConfig() вернул ошибку: %v", err)
				}
				if dbConfig.DatabaseDSN != testDatabaseDSN {
					t.Fatalf("DSN прочитан неверно")
				}
				if storageConfig.AccessKey != testAccessKey || storageConfig.SecretKey != testSecretKey {
					t.Fatal("S3-конфигурация прочитана неверно")
				}
				return
			}

			if err == nil {
				t.Fatal("loadServeConfig() не вернул ошибку")
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("ошибка %q не называет параметр %s", err, test.wantErr)
			}
			for _, secret := range []string{testAccessKey, testSecretKey, testDatabaseDSN, "local-only-db-password"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("ошибка раскрывает значение параметра: %q", err)
				}
			}
		})
	}
}

func TestLoadServeConfigRejectsInvalidEndpoint(t *testing.T) {
	t.Parallel()

	env := serveEnv()
	env["S3_ENDPOINT"] = "storage:8333"

	if _, _, err := loadServeConfig(envGetter(env)); err == nil {
		t.Fatal("loadServeConfig() принял endpoint без схемы")
	} else if !strings.Contains(err.Error(), "S3_ENDPOINT") {
		t.Fatalf("ошибка не называет параметр: %q", err)
	}
}

// TestOwnerRecoverRejectsArguments проверяет, что пароль нельзя передать
// аргументом командной строки: команда с аргументами завершается до чтения
// конфигурации и не выполняет операцию.
func TestOwnerRecoverRejectsArguments(t *testing.T) {
	t.Parallel()

	if code := runOwnerRecover([]string{"--password", "secret"}); code != 2 {
		t.Fatalf("код возврата %d, ожидался 2", code)
	}
}

// TestReadConfirmedPasswordFromPipe проверяет неинтерактивный ввод без эха:
// строка читается из stdin, завершающий перевод строки отбрасывается, а
// несовпадение подтверждения отклоняется.
func TestReadConfirmedPasswordFromPipe(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "password.txt")
	if err := os.WriteFile(path, []byte("correct horse battery staple\ncorrect horse battery staple\n"), 0o600); err != nil {
		t.Fatalf("не удалось создать временный ввод: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("не удалось открыть временный ввод: %v", err)
	}
	defer file.Close()

	value, err := readConfirmedPassword(newPasswordInput(file, io.Discard))
	if err != nil {
		t.Fatalf("readConfirmedPassword() вернул ошибку: %v", err)
	}
	if value != "correct horse battery staple" {
		t.Fatal("пароль прочитан неверно")
	}

	mismatch := filepath.Join(t.TempDir(), "mismatch.txt")
	if err := os.WriteFile(mismatch, []byte("first password value\nsecond password value\n"), 0o600); err != nil {
		t.Fatalf("не удалось создать временный ввод: %v", err)
	}
	file2, err := os.Open(mismatch)
	if err != nil {
		t.Fatalf("не удалось открыть временный ввод: %v", err)
	}
	defer file2.Close()
	if _, err := readConfirmedPassword(newPasswordInput(file2, io.Discard)); err == nil {
		t.Fatal("несовпадающие пароли приняты")
	}
}

// TestReadinessCheckerMatrix проверяет, что производственная сборка использует
// реальные проверки database и storage в фиксированном порядке и не содержит
// состояния not_integrated ни при каком сочетании отказов.
func TestReadinessCheckerMatrix(t *testing.T) {
	t.Parallel()

	databaseErr := errors.New("PostgreSQL недоступен")
	storageErr := errors.New("хранилище недоступно")
	probe := func(err error) func(context.Context) error {
		return func(context.Context) error { return err }
	}

	tests := []struct {
		name       string
		database   error
		storage    error
		wantStatus string
		wantStates []string
	}{
		{name: "обе доступны", wantStatus: health.StatusOK, wantStates: []string{health.CheckOK, health.CheckOK}},
		{name: "база недоступна", database: databaseErr, wantStatus: health.StatusDegraded, wantStates: []string{health.CheckFailed, health.CheckOK}},
		{name: "хранилище недоступно", storage: storageErr, wantStatus: health.StatusDegraded, wantStates: []string{health.CheckOK, health.CheckFailed}},
		{name: "обе недоступны", database: databaseErr, storage: storageErr, wantStatus: health.StatusDegraded, wantStates: []string{health.CheckFailed, health.CheckFailed}},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := newReadinessChecker(probe(test.database), probe(test.storage)).Evaluate(context.Background())

			if report.Status != test.wantStatus {
				t.Fatalf("статус = %q, ожидался %q", report.Status, test.wantStatus)
			}
			wantNames := []string{"database", "storage"}
			if len(report.Checks) != len(wantNames) {
				t.Fatalf("получено %d проверок, ожидалось %d", len(report.Checks), len(wantNames))
			}
			for i, name := range wantNames {
				check := report.Checks[i]
				if check.Name != name {
					t.Fatalf("проверка %d = %q, ожидалась %q", i, check.Name, name)
				}
				if check.State != test.wantStates[i] {
					t.Fatalf("проверка %q в состоянии %q, ожидалось %q", check.Name, check.State, test.wantStates[i])
				}
				if check.State == health.CheckNotIntegrated {
					t.Fatalf("производственная проверка %q осталась not_integrated", check.Name)
				}
			}
		})
	}
}

// TestReadinessCheckerPassesRequestContext проверяет, что отмена HTTP-запроса
// доходит до обеих проверок.
func TestReadinessCheckerPassesRequestContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	observed := 0
	probe := func(probeCtx context.Context) error {
		observed++
		return probeCtx.Err()
	}

	report := newReadinessChecker(probe, probe).Evaluate(ctx)
	if observed != 2 {
		t.Fatalf("отмена не передана в проверки: вызвано %d из 2", observed)
	}
	if report.Status != health.StatusDegraded {
		t.Fatalf("статус = %q, ожидался %q", report.Status, health.StatusDegraded)
	}
}

// TestReadinessDoesNotLeakStorageSecrets использует настоящий storage.Client,
// направленный на закрытый сервер: отказ хранилища не должен раскрывать ключи,
// endpoint или исходную ошибку SDK ни в HTTP-ответе, ни в журнале.
func TestReadinessDoesNotLeakStorageSecrets(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.NotFoundHandler())
	endpoint := server.URL
	server.Close()

	client, err := storage.New(storage.Config{
		Endpoint:  endpoint,
		Region:    "us-east-1",
		AccessKey: testAccessKey,
		SecretKey: testSecretKey,
		Bucket:    "familyspace-media",
	})
	if err != nil {
		t.Fatalf("storage.New() вернул ошибку: %v", err)
	}

	var logs bytes.Buffer
	handler := httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: "core-api", Version: "test", Commit: "test"},
		Checker: newReadinessChecker(func(context.Context) error { return nil }, client.CheckBucket),
		Logger:  slog.New(slog.NewJSONHandler(&logs, nil)),
	})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/status", nil))

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("/v1/status вернул %d, ожидался 503: %s", recorder.Code, recorder.Body.String())
	}
	report := newReadinessChecker(func(context.Context) error { return nil }, client.CheckBucket).Evaluate(context.Background())
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("отчёт не сериализуется: %v", err)
	}

	for _, output := range []string{recorder.Body.String(), logs.String(), string(encoded)} {
		for _, secret := range []string{testAccessKey, testSecretKey, endpoint, "http://", "https://"} {
			if strings.Contains(output, secret) {
				t.Fatalf("вывод раскрывает %q: %s", secret, output)
			}
		}
	}
}
