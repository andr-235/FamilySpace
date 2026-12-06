//go:build integration

package spacedeletion

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// wakeGuardDSN возвращает DSN изолированной базы интеграционного прогона.
// Значение не выводится в сообщения: строка содержит пароль.
func wakeGuardDSN(t *testing.T) string {
	t.Helper()

	dsn := strings.TrimSpace(os.Getenv("CORE_DATABASE_DSN"))
	if dsn == "" {
		t.Fatal("не задан CORE_DATABASE_DSN: интеграционные тесты запускаются в изолированном Compose-проекте")
	}
	return dsn
}

// wakeGuardPool поднимает пул к изолированной базе интеграционного прогона.
func wakeGuardPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	config, err := pgxpool.ParseConfig(wakeGuardDSN(t))
	if err != nil {
		t.Fatal("не удалось разобрать строку подключения (значение не выводится)")
	}
	config.MaxConns = 4
	config.MinConns = 0
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal("не удалось создать пул (значение строки подключения не выводится)")
	}
	t.Cleanup(pool.Close)
	return pool
}

// wakeGuardKey возвращает случайный advisory-ключ: реальные ключи очистки
// удерживаются другими интеграционными тестами, а проверяется решение о
// сигнале, а не конкретное значение ключа.
func wakeGuardKey(t *testing.T) int64 {
	t.Helper()

	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("не удалось получить тестовый ключ: %v", err)
	}
	key := int64(binary.LittleEndian.Uint64(raw[:]))
	if key == 0 {
		key = 1
	}
	return key
}

// TestCheckDueRealGuardReleaseFailureDoesNotSignal проверяет на реальном Guard и
// реальном PostgreSQL, что неподтверждённое освобождение после перехода не
// порождает сигнал и возвращает безопасную ошибку. Отчёт освобождения
// подменяется после фактического освобождения ключей: серверная часть Guard
// проверена отдельно, здесь проверяется решение checkDue по контракту отчёта.
func TestCheckDueRealGuardReleaseFailureDoesNotSignal(t *testing.T) {
	t.Parallel()

	pool := wakeGuardPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tests := []struct {
		name   string
		mutate func(*pgadvisory.ReleaseReport)
		reason string
	}{
		{
			name: "unlock вернул false",
			mutate: func(report *pgadvisory.ReleaseReport) {
				report.OK = false
				report.UnlockFalse = true
				report.FailedKey = wakeGuardKey(t)
				report.HasFailedKey = true
				report.Excluded = true
				report.Reason = pgadvisory.ReasonAdvisoryUnlockFalse
			},
			reason: "advisory_unlock_false",
		},
		{
			name: "ошибка unlock",
			mutate: func(report *pgadvisory.ReleaseReport) {
				report.OK = false
				report.UnlockError = errors.New("unlock failed")
				report.FailedKey = wakeGuardKey(t)
				report.HasFailedKey = true
				report.Excluded = true
				report.Reason = pgadvisory.ReasonAdvisoryUnlockFailed
			},
			reason: "advisory_unlock_failed",
		},
		{
			name: "ошибка Close исключённого соединения",
			mutate: func(report *pgadvisory.ReleaseReport) {
				report.OK = true
				report.CloseError = errors.New("close failed")
				report.Excluded = true
				report.CloseReason = pgadvisory.ReasonAdvisoryConnectionCloseFailed
			},
			reason: "advisory_connection_close_failed",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			keys := []int64{wakeGuardKey(t), wakeGuardKey(t)}
			var realReport pgadvisory.ReleaseReport

			service := &Service{
				pool: pool,
				passSteps: &passSteps{transition: func(context.Context, string) (bool, error) {
					return true, nil
				}},
				wake: make(chan struct{}, 1),
				acquireGuard: func(acquireCtx context.Context) (pgadvisory.AcquireResult, lockRelease) {
					result := pgadvisory.Acquire(acquireCtx, pool, keys...)
					if result.Guard == nil {
						return result, nil
					}
					return result, func() pgadvisory.ReleaseReport {
						realReport = result.Guard.Release()
						report := realReport
						test.mutate(&report)
						return report
					}
				},
			}

			due, err := service.checkDue(ctx, "space-1")
			if err != nil {
				t.Fatalf("checkDue вернул ошибку: %v", err)
			}
			if !due.Transitioned {
				t.Fatal("подтверждённый переход потерян")
			}
			if !due.CleanupFailed {
				t.Fatal("неподтверждённое освобождение не отмечено")
			}
			if due.CleanupReason != test.reason {
				t.Fatalf("CleanupReason = %q, ожидалась %q", due.CleanupReason, test.reason)
			}
			if transitioned, safeErr := compatibleCheckDue(due, err); !transitioned ||
				!errors.Is(safeErr, ErrUnavailable) {
				t.Fatalf("CheckDue = (%t, %v), ожидалось (true, ErrUnavailable)", transitioned, safeErr)
			}
			if got := len(service.wake); got != 0 {
				t.Fatalf("при неподтверждённом освобождении в канале %d токенов", got)
			}
			if !realReport.OK {
				t.Fatalf("фактическое освобождение Guard не подтверждено: %+v", realReport)
			}

			// Ключи действительно свободны: подмена отчёта не скрыла утечку
			// серверной блокировки.
			probe, err := pgx.Connect(ctx, wakeGuardDSN(t))
			if err != nil {
				t.Fatalf("не удалось открыть наблюдающее соединение: %v", err)
			}
			defer func() { _ = probe.Close(ctx) }()
			for _, key := range keys {
				var locked bool
				if err := probe.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil {
					t.Fatalf("не удалось проверить ключ: %v", err)
				}
				if !locked {
					t.Fatalf("ключ %d остался занят после освобождения", key)
				}
				if _, err := probe.Exec(ctx, `SELECT pg_advisory_unlock($1)`, key); err != nil {
					t.Fatalf("не удалось освободить проверочный ключ: %v", err)
				}
			}
		})
	}
}
