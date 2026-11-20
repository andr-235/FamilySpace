// Package migrate применяет миграции схемы Chat через goose.
//
// Каталог миграций читается из файловой системы (os.DirFS): в runtime-образе
// он лежит рядом с бинарником, поэтому путь не зависит от рабочего каталога.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const (
	// DefaultDir — каталог миграций в будущем runtime-образе Chat.
	DefaultDir = "/app/migrations"
	// DefaultLockTimeout — время ожидания блокировки другим процессом.
	DefaultLockTimeout = 30 * time.Second

	lockRetryInterval = 250 * time.Millisecond
	connectTimeout    = 5 * time.Second
)

var (
	// ErrUnavailable — обезличенное описание отказа подключения к PostgreSQL.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
	// ErrLockTimeout — блокировка не получена за отведённое время.
	ErrLockTimeout = errors.New("блокировка миграций не получена")
	// ErrMigrationFailed — миграция завершилась ошибкой; подробности не
	// раскрываются, чтобы не вывести строку подключения или учётные данные.
	ErrMigrationFailed = errors.New("миграции не применены")
)

// Run применяет все неприменённые миграции из dir.
//
// Миграции выполняются под сессионной advisory-блокировкой PostgreSQL:
// конкурентный процесс ждёт её освобождения в пределах lockTimeout, после чего
// повторно читает состояние версий и не применяет уже выполненные миграции.
func Run(ctx context.Context, dsn, dir string, lockTimeout time.Duration, logger *slog.Logger) error {
	if lockTimeout <= 0 {
		return errors.New("таймаут ожидания блокировки --lock-timeout должен быть больше нуля")
	}
	if err := checkDir(dir); err != nil {
		return err
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		// Ошибка разбора строки подключения может содержать её значение.
		return errors.New("CHAT_DATABASE_DSN не может быть использован для подключения к PostgreSQL")
	}
	defer db.Close()

	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		db,
		os.DirFS(dir),
		goose.WithSessionLocker(sessionLocker{
			timeout: lockTimeout,
			lockID:  lock.DefaultLockID,
		}),
		goose.WithDisableGlobalRegistry(true),
		goose.WithSlog(logger),
	)
	if err != nil {
		if errors.Is(err, goose.ErrNoMigrations) {
			return fmt.Errorf("%w: в каталоге миграций %s нет файлов", ErrMigrationFailed, dir)
		}
		return fmt.Errorf("%w: каталог миграций не прочитан", ErrMigrationFailed)
	}

	pingCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	err = provider.Ping(pingCtx)
	cancel()
	if err != nil {
		return ErrUnavailable
	}

	applied, err := provider.Up(ctx)
	if err != nil {
		if errors.Is(err, ErrLockTimeout) {
			return fmt.Errorf("не удалось получить блокировку миграций за %s: %w", lockTimeout, ErrLockTimeout)
		}
		return safeMigrationError(err)
	}

	logger.Info("миграции применены", "dir", dir, "applied", len(applied))
	return nil
}

// safeMigrationError называет версию и файл миграции, но не передаёт текст
// ошибки драйвера, который может содержать сведения о подключении.
func safeMigrationError(err error) error {
	var partialErr *goose.PartialError
	if errors.As(err, &partialErr) && partialErr.Failed != nil && partialErr.Failed.Source != nil {
		source := partialErr.Failed.Source
		if source.Path != "" {
			return fmt.Errorf("%w: миграция %d (%s)", ErrMigrationFailed, source.Version, path.Base(source.Path))
		}
		return fmt.Errorf("%w: миграция %d", ErrMigrationFailed, source.Version)
	}
	return ErrMigrationFailed
}

func checkDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("каталог миграций %s недоступен", dir)
	}
	return nil
}

// sessionLocker — сессионная advisory-блокировка PostgreSQL для критической
// секции применения миграций.
//
// Используется тот же идентификатор, что и у goose (lock.DefaultLockID), поэтому
// блокировка совместима с goose CLI. Собственная реализация вместо
// lock.NewPostgresSessionLocker даёт точный таймаут --lock-timeout (у goose
// ожидание задаётся в секундах и не отличает таймаут от отказа соединения).
type sessionLocker struct {
	timeout time.Duration
	lockID  int64
}

func (l sessionLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	deadline := time.Now().Add(l.timeout)
	for {
		var acquired bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", l.lockID).Scan(&acquired); err != nil {
			return err
		}
		if acquired {
			return nil
		}
		if !time.Now().Before(deadline) {
			return ErrLockTimeout
		}
		wait := min(lockRetryInterval, time.Until(deadline))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (l sessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	var released bool
	return conn.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1)", l.lockID).Scan(&released)
}
