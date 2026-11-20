package migrate

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func TestRunRejectsNonPositiveLockTimeout(t *testing.T) {
	t.Parallel()

	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:5432/familyspace_chat", t.TempDir(), 0, discardLogger())
	if err == nil {
		t.Fatal("Run() принял нулевой таймаут блокировки")
	}
	if !strings.Contains(err.Error(), "--lock-timeout") {
		t.Fatalf("ошибка не называет параметр: %q", err)
	}
}

func TestRunMalformedDSNDoesNotLeak(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeMigration(t, dir)

	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:not-a-port/familyspace_chat", dir, time.Second, discardLogger())
	if err == nil {
		t.Fatal("Run() принял некорректную строку подключения")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
	}
	for _, secret := range []string{"local-only-secret", "not-a-port", "postgres://"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ошибка раскрывает значение параметра %q: %q", secret, err)
		}
	}
}

func TestRunRejectsMissingMigrationsDir(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:5432/familyspace_chat", missing, time.Second, discardLogger())
	if err == nil {
		t.Fatal("Run() принял отсутствующий каталог миграций")
	}
	if !strings.Contains(err.Error(), missing) {
		t.Fatalf("ошибка не называет каталог: %q", err)
	}
	for _, secret := range []string{"local-only-secret", "postgres://"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ошибка раскрывает значение параметра %q: %q", secret, err)
		}
	}
}

func TestRunRejectsEmptyMigrationsDir(t *testing.T) {
	t.Parallel()

	// NewProvider читает файловую систему и не подключается к базе, поэтому
	// проверка не требует PostgreSQL.
	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:5432/familyspace_chat", t.TempDir(), time.Second, discardLogger())
	if err == nil {
		t.Fatal("Run() принял пустой каталог миграций")
	}
	if !strings.Contains(err.Error(), "нет файлов") {
		t.Fatalf("ошибка не объясняет отсутствие миграций: %q", err)
	}
}

func TestRunRespectsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	dir := t.TempDir()
	// Каталог должен содержать миграцию: иначе provider завершится раньше
	// сетевой проверки, и тест не проверит распространение отмены.
	writeMigration(t, dir)

	started := time.Now()
	err := Run(ctx, "postgres://user:local-only-secret@192.0.2.1:5432/familyspace_chat?sslmode=disable", dir, time.Second, discardLogger())
	if err == nil {
		t.Fatal("Run() подтвердил доступность при отменённом контексте")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка = %v, ожидалась ErrUnavailable", err)
	}
	if elapsed := time.Since(started); elapsed > connectTimeout {
		t.Fatalf("Run() не ограничен контекстом: %s", elapsed)
	}
}

func writeMigration(t *testing.T, dir string) {
	t.Helper()

	const body = "-- +goose Up\nSELECT 1;\n\n-- +goose Down\nSELECT 1;\n"
	if err := os.WriteFile(filepath.Join(dir, "00001_probe.sql"), []byte(body), 0o600); err != nil {
		t.Fatalf("не удалось создать тестовую миграцию: %v", err)
	}
}

func TestSafeMigrationErrorNamesMigrationWithoutDetails(t *testing.T) {
	t.Parallel()

	err := &goose.PartialError{
		Failed: &goose.MigrationResult{
			Source: &goose.Source{Type: goose.TypeSQL, Path: "/app/migrations/00002_failing.sql", Version: 2},
		},
		Err: errors.New("failed to run SQL migration: postgres://familyspace_chat:local-only-secret@postgres"),
	}

	got := safeMigrationError(err)
	if got == nil {
		t.Fatal("safeMigrationError() не вернул ошибку")
	}
	for _, want := range []string{"миграция 2", "00002_failing.sql"} {
		if !strings.Contains(got.Error(), want) {
			t.Fatalf("ошибка не содержит %q: %q", want, got)
		}
	}
	for _, secret := range []string{"local-only-secret", "postgres://"} {
		if strings.Contains(got.Error(), secret) {
			t.Fatalf("ошибка раскрывает %q: %q", secret, got)
		}
	}
}

func TestSafeMigrationErrorHidesUnknownCause(t *testing.T) {
	t.Parallel()

	got := safeMigrationError(errors.New("dial tcp: connection refused"))
	if !errors.Is(got, ErrMigrationFailed) {
		t.Fatalf("ошибка = %v, ожидалась ErrMigrationFailed", got)
	}
	if strings.Contains(got.Error(), "dial tcp") {
		t.Fatalf("ошибка раскрывает детали драйвера: %q", got)
	}
}
