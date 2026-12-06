//go:build integration

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// trackedPool сообщает, когда настоящий pgxpool.Close действительно вернулся.
type trackedPool struct {
	*pgxpool.Pool
	closed chan struct{}
}

func (p *trackedPool) Close() {
	p.Pool.Close()
	close(p.closed)
}

// TestClosePoolBoundsRealPgxpoolClose проверяет D2 на фактической версии
// pgxpool: Close блокируется, пока соединение не возвращено в пул, а
// ограниченное ожидание не позволяет этому блокировать выход процесса.
func TestClosePoolBoundsRealPgxpoolClose(t *testing.T) {
	dsn := os.Getenv("CORE_DATABASE_DSN")
	if dsn == "" {
		t.Skip("CORE_DATABASE_DSN не задан: нужен реальный PostgreSQL")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("пул не создан: %v", err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		pool.Close()
		t.Fatalf("соединение не получено: %v", err)
	}
	released := false
	defer func() {
		if !released {
			conn.Release()
		}
	}()

	tracked := &trackedPool{Pool: pool, closed: make(chan struct{})}
	budget := stopBudget{wait: time.Second, close: 100 * time.Millisecond, grace: 5 * time.Second}
	if budget.closePool(tracked, time.Now, time.Now()) {
		t.Fatal("pgxpool.Close подтверждён при удержанном соединении")
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 1 {
		t.Fatalf("до освобождения пул удерживает %d соединений, ожидалось 1", acquired)
	}

	conn.Release()
	released = true
	waitClosed(t, tracked.closed, "настоящий pgxpool.Close после освобождения соединения")
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после закрытия пул удерживает %d соединений", acquired)
	}
}
