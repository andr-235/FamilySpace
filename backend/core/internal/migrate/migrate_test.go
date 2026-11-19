package migrate

import (
	"context"
	"errors"
	"io"
	"log/slog"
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

	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:5432/familyspace", t.TempDir(), 0, discardLogger())
	if err == nil {
		t.Fatal("Run() принял нулевой таймаут блокировки")
	}
	if !strings.Contains(err.Error(), "--lock-timeout") {
		t.Fatalf("ошибка не называет параметр: %q", err)
	}
}

func TestRunRejectsMissingMigrationsDir(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:5432/familyspace", missing, time.Second, discardLogger())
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
	err := Run(context.Background(), "postgres://user:local-only-secret@postgres:5432/familyspace", t.TempDir(), time.Second, discardLogger())
	if err == nil {
		t.Fatal("Run() принял пустой каталог миграций")
	}
	if !strings.Contains(err.Error(), "нет файлов") {
		t.Fatalf("ошибка не объясняет отсутствие миграций: %q", err)
	}
}

func TestSafeMigrationErrorNamesMigrationWithoutDetails(t *testing.T) {
	t.Parallel()

	err := &goose.PartialError{
		Failed: &goose.MigrationResult{
			Source: &goose.Source{Type: goose.TypeSQL, Path: "/app/migrations/00002_failing.sql", Version: 2},
		},
		Err: errors.New("failed to run SQL migration: postgres://familyspace_core:local-only-secret@postgres"),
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
