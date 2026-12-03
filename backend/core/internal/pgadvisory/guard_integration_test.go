//go:build integration

package pgadvisory

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const integrationDSNParameter = "CORE_DATABASE_DSN"

func integrationDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv(integrationDSNParameter))
	if dsn == "" {
		t.Fatalf("не задан %s: интеграционные тесты запускаются в изолированном Compose-проекте", integrationDSNParameter)
	}
	return dsn
}

func integrationPool(t *testing.T, dsn string, maxConns int32) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("не удалось разобрать строку подключения (значение не выводится)")
	}
	config.MaxConns = maxConns
	config.MinConns = 0
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal("не удалось создать пул (значение строки подключения не выводится)")
	}
	t.Cleanup(pool.Close)
	return pool
}

func observerConn(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("не удалось открыть наблюдающее соединение")
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = conn.Close(closeCtx)
	})
	return conn
}

func testKey(t *testing.T) int64 {
	t.Helper()
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal("не удалось получить тестовый ключ")
	}
	key := int64(binary.LittleEndian.Uint64(raw[:]))
	if key == 0 {
		key = 1
	}
	return key
}

func backendPID(t *testing.T, conn interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) int64 {
	t.Helper()
	var pid int64
	if err := conn.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal("не удалось прочитать backend PID")
	}
	return pid
}

func guardPID(t *testing.T, g *guard) int64 {
	t.Helper()
	var pid int64
	if err := g.conn.queryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal("не удалось прочитать backend PID Guard")
	}
	return pid
}

func lockCountForPIDKey(ctx context.Context, conn interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, pid, key int64) (int64, error) {
	var count int64
	err := conn.QueryRow(ctx, `
		SELECT count(*)
		FROM pg_locks
		WHERE pid = $1
		  AND locktype = 'advisory'
		  AND objsubid = 1
		  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		  AND ((classid::bigint << 32) | objid::bigint) = $2`,
		pid, key,
	).Scan(&count)
	return count, err
}

func waitUntil(t *testing.T, what string, timeout time.Duration, condition func(context.Context) (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		ok, err := condition(ctx)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: условие не выполнено за %s", what, timeout)
		}
		// Интервал опроса — не доказательство завершения; доказательство —
		// наблюдаемое состояние pg_stat_activity/pg_locks в пределах дедлайна.
		time.Sleep(20 * time.Millisecond)
	}
}

func waitSessionGone(t *testing.T, observer *pgx.Conn, pid int64) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("сессия %d не завершилась", pid), 10*time.Second,
		func(ctx context.Context) (bool, error) {
			var count int64
			if err := observer.QueryRow(ctx,
				`SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, pid).Scan(&count); err != nil {
				return false, err
			}
			return count == 0, nil
		})
}

func waitLockGoneForPID(t *testing.T, observer *pgx.Conn, pid, key int64) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("блокировка pid=%d key=%d не исчезла", pid, key), 10*time.Second,
		func(ctx context.Context) (bool, error) {
			count, err := lockCountForPIDKey(ctx, observer, pid, key)
			if err != nil {
				return false, err
			}
			return count == 0, nil
		})
}

func TestGuardIntegrationCleanConnection(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)

	keys := []int64{testKey(t), testKey(t)}
	result := prepare(context.Background(), pool, keys)
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое соединение", result.outcome, result.err)
	}
	defer result.guard.release()

	if result.attempts != 1 || len(result.closeReports) != 0 {
		t.Fatalf("attempts=%d reports=%d, ожидалась одна проверка без исключения", result.attempts, len(result.closeReports))
	}
	pid := guardPID(t, result.guard)
	for _, key := range keys {
		count, err := lockCountForPIDKey(context.Background(), observer, pid, key)
		if err != nil {
			t.Fatal("не удалось прочитать pg_locks")
		}
		if count != 0 {
			t.Fatalf("проверка acquire-нула advisory-блокировку key=%d на pid=%d", key, pid)
		}
	}
}

func TestGuardIntegrationResidualExcludedAndRetried(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	key := testKey(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение A")
	}
	pidA := backendPID(t, conn)
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
		conn.Release()
		t.Fatalf("не удалось захватить тестовую блокировку: locked=%v err=%v", locked, err)
	}
	// Намеренное возвращение A в пул без unlock воспроизводит дефект.
	conn.Release()

	count, err := lockCountForPIDKey(ctx, observer, pidA, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks")
	}
	if count == 0 {
		t.Fatal("тестовая блокировка не осталась на соединении A")
	}

	result := prepare(context.Background(), pool, []int64{key})
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое второе соединение", result.outcome, result.err)
	}
	defer result.guard.release()

	if result.attempts != 2 {
		t.Fatalf("attempts=%d, ожидалось две попытки", result.attempts)
	}
	if len(result.closeReports) != 1 || result.closeReports[0].Err != nil {
		t.Fatalf("CloseReport = %v, ожидался один успешный Close", result.closeReports)
	}

	pidB := guardPID(t, result.guard)
	if pidB == pidA {
		t.Fatalf("второе соединение имеет тот же PID %d: физическое соединение не заменено", pidB)
	}
	countB, err := lockCountForPIDKey(context.Background(), observer, pidB, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks второго соединения")
	}
	if countB != 0 {
		t.Fatalf("новое соединение B (pid=%d) содержит остаток key=%d", pidB, key)
	}

	waitSessionGone(t, observer, pidA)
	waitLockGoneForPID(t, observer, pidA, key)
	t.Logf("postgres: A pid=%d исключён, B pid=%d; остаток key=%d снят после завершения A", pidA, pidB, key)
}

func TestGuardIntegrationResidualOnBothUnknown(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 2)
	observer := observerConn(t, dsn)
	keyA := testKey(t)
	keyB := testKey(t)
	keys := []int64{keyA, keyB}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение A")
	}
	second, err := pool.Acquire(ctx)
	if err != nil {
		first.Release()
		t.Fatal("не удалось получить соединение B")
	}
	pidA := backendPID(t, first)
	pidB := backendPID(t, second)
	if pidA == pidB {
		first.Release()
		second.Release()
		t.Fatal("пул выдал одно физическое соединение дважды")
	}
	// Каждое соединение загрязнено своим ключом из проверяемого набора. Это
	// детерминированно: оба соединения содержат остаток, порядок выдачи пула
	// не влияет на результат.
	for conn, key := range map[*pgxpool.Conn]int64{first: keyA, second: keyB} {
		var locked bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
			first.Release()
			second.Release()
			t.Fatalf("не удалось захватить тестовую блокировку: locked=%v err=%v", locked, err)
		}
	}
	first.Release()
	second.Release()

	result := prepare(context.Background(), pool, keys)
	if result.outcome != prepareStatusUnknown || result.guard != nil {
		t.Fatalf("outcome=%v guard=%v, ожидался StatusUnknown без Guard", result.outcome, result.guard)
	}
	if result.attempts != 2 || len(result.closeReports) != 2 {
		t.Fatalf("attempts=%d reports=%d, ожидались две попытки и два исключения", result.attempts, len(result.closeReports))
	}

	waitSessionGone(t, observer, pidA)
	waitSessionGone(t, observer, pidB)
	waitLockGoneForPID(t, observer, pidA, keyA)
	waitLockGoneForPID(t, observer, pidB, keyB)
	t.Logf("postgres: оба соединения исключены (pid=%d key=%d, pid=%d key=%d); третья попытка не выполнялась",
		pidA, keyA, pidB, keyB)
}

func TestGuardIntegrationRepeatedAcquireDetected(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	key := testKey(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение A")
	}
	pidA := backendPID(t, conn)
	for i := 0; i < 2; i++ {
		var locked bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
			conn.Release()
			t.Fatalf("повторный захват %d не выполнен: locked=%v err=%v", i+1, locked, err)
		}
	}
	conn.Release()

	count, err := lockCountForPIDKey(ctx, observer, pidA, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks")
	}
	if count == 0 {
		t.Fatal("повторно приобретённый ключ не виден в pg_locks")
	}

	result := prepare(context.Background(), pool, []int64{key})
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось исключение и чистое второе соединение", result.outcome, result.err)
	}
	defer result.guard.release()
	if result.attempts != 2 || len(result.closeReports) != 1 {
		t.Fatalf("attempts=%d reports=%d, ожидалось одно исключение", result.attempts, len(result.closeReports))
	}
	waitSessionGone(t, observer, pidA)
	waitLockGoneForPID(t, observer, pidA, key)
	t.Logf("postgres: повторный захват key=%d обнаружен; pid=%d исключён без одиночного unlock", key, pidA)
}

func TestGuardIntegrationForeignLockUntouched(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	foreign := observerConn(t, dsn)
	observer := observerConn(t, dsn)
	key := testKey(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	foreignPID := backendPID(t, foreign)
	var locked bool
	if err := foreign.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
		t.Fatalf("чужое соединение не захватило ключ: locked=%v err=%v", locked, err)
	}

	result := prepare(context.Background(), pool, []int64{key})
	if result.outcome != prepareReady || result.guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое соединение A", result.outcome, result.err)
	}
	defer result.guard.release()
	if result.attempts != 1 || len(result.closeReports) != 0 {
		t.Fatalf("attempts=%d reports=%d, чужое владение не является остатком A", result.attempts, len(result.closeReports))
	}

	count, err := lockCountForPIDKey(ctx, observer, foreignPID, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks")
	}
	if count == 0 {
		t.Fatal("блокировка чужого соединения снята проверкой")
	}
	guardPIDValue := guardPID(t, result.guard)
	guardCount, err := lockCountForPIDKey(ctx, observer, guardPIDValue, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks")
	}
	if guardCount != 0 {
		t.Fatalf("соединение A (pid=%d) содержит чужой ключ", guardPIDValue)
	}
	t.Logf("postgres: блокировка pid=%d сохранена; соединение pid=%d чистое", foreignPID, guardPIDValue)
}

type directDedicated struct {
	conn *pgx.Conn
}

func (d directDedicated) queryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return d.conn.QueryRow(ctx, sql, args...)
}

func (d directDedicated) release() {}

func (d directDedicated) hijack() closeableConn {
	return d.conn
}

func TestGuardIntegrationBigintKeyMapping(t *testing.T) {
	dsn := integrationDSN(t)
	conn := observerConn(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	keys := []int64{
		0,
		1,
		1 << 32,
		(1 << 40) + 12345,
		-1,
		-2,
		math.MaxInt64,
		math.MinInt64,
		1234567890123,
	}
	for _, key := range keys {
		var locked bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
			t.Fatalf("не удалось захватить key=%d: locked=%v err=%v", key, locked, err)
		}
	}

	count, err := checkResidualLocks(ctx, directDedicated{conn: conn}, keys)
	if err != nil {
		t.Fatalf("проверка остатка не выполнена: %v", err)
	}
	if count < int64(len(keys)) {
		t.Fatalf("проверка нашла %d блокировок, ожидалось не меньше %d", count, len(keys))
	}

	rows, err := conn.Query(ctx, `
		SELECT ((classid::bigint << 32) | objid::bigint)
		FROM pg_locks
		WHERE pid = pg_backend_pid()
		  AND locktype = 'advisory'
		  AND objsubid = 1`)
	if err != nil {
		t.Fatalf("чтение pg_locks не выполнено: %v", err)
	}
	seen := map[int64]struct{}{}
	for rows.Next() {
		var key int64
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			t.Fatalf("Scan ключа не выполнен: %v", err)
		}
		seen[key] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("чтение pg_locks завершилось ошибкой: %v", err)
	}
	for _, key := range keys {
		if _, ok := seen[key]; !ok {
			t.Fatalf("key=%d не восстановлен из classid/objid", key)
		}
		if got := ((key >> 32) << 32) | (key & 0xFFFFFFFF); got != key {
			t.Fatalf("локальная реконструкция key=%d дала %d", key, got)
		}
	}

	for _, key := range keys {
		var unlocked bool
		if err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, key).Scan(&unlocked); err != nil || !unlocked {
			t.Fatalf("unlock key=%d не выполнен: unlocked=%v err=%v", key, unlocked, err)
		}
	}

	// Пара int4/int4 имеет objsubid = 2 и не должна смешиваться с bigint.
	// Ключ (0, 1) в bigint-пространстве соответствует key = 1.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1::int4, $2::int4)`, int32(0), int32(1)); err != nil {
		t.Fatalf("пара int4/int4 не захвачена: %v", err)
	}
	pairCount, err := checkResidualLocks(ctx, directDedicated{conn: conn}, []int64{1})
	if err != nil {
		t.Fatalf("проверка пары int4/int4 не выполнена: %v", err)
	}
	if pairCount != 0 {
		t.Fatalf("пара int4/int4 ошибочно принята за bigint key=1: count=%d", pairCount)
	}
	var pairUnlocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1::int4, $2::int4)`, int32(0), int32(1)).
		Scan(&pairUnlocked); err != nil || !pairUnlocked {
		t.Fatalf("пара int4/int4 не освобождена: unlocked=%v err=%v", pairUnlocked, err)
	}

	// Отсутствующий в наборе ключ не считается остатком проверяемого набора.
	otherKey := testKey(t)
	if otherKey == 0 {
		otherKey = 2
	}
	var otherLocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, otherKey).Scan(&otherLocked); err != nil || !otherLocked {
		t.Fatalf("дополнительный ключ не захвачен: locked=%v err=%v", otherLocked, err)
	}
	otherCount, err := checkResidualLocks(ctx, directDedicated{conn: conn}, keys)
	if err != nil {
		t.Fatalf("проверка набора с лишним ключом не выполнена: %v", err)
	}
	if otherCount != 0 {
		t.Fatalf("непереданный ключ принят за остаток проверяемого набора: count=%d", otherCount)
	}
	var otherUnlocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, otherKey).Scan(&otherUnlocked); err != nil || !otherUnlocked {
		t.Fatalf("дополнительный ключ не освобождён: unlocked=%v err=%v", otherUnlocked, err)
	}

	t.Logf("postgres: bigint-ключи (включая 0, ±1, MaxInt64, MinInt64) восстановлены из classid/objid; objsubid=1 не смешан с парой int4")
}

func TestGuardIntegrationRepeatedExclusionDoesNotLeak(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	key := testKey(t)

	for run := 0; run < 3; run++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		conn, err := pool.Acquire(ctx)
		if err != nil {
			cancel()
			t.Fatal("не удалось получить соединение A")
		}
		pid := backendPID(t, conn)
		var locked bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
			conn.Release()
			cancel()
			t.Fatalf("прогон %d: блокировка не захвачена: locked=%v err=%v", run, locked, err)
		}
		conn.Release()
		cancel()

		result := prepare(context.Background(), pool, []int64{key})
		if result.outcome != prepareReady || result.guard == nil {
			t.Fatalf("прогон %d: outcome=%v err=%v", run, result.outcome, result.err)
		}
		if result.attempts != 2 || len(result.closeReports) != 1 {
			t.Fatalf("прогон %d: attempts=%d reports=%d", run, result.attempts, len(result.closeReports))
		}
		result.guard.release()
		waitSessionGone(t, observer, pid)
		waitLockGoneForPID(t, observer, pid, key)
	}

	stats := pool.Stat()
	if stats.AcquiredConns() != 0 || stats.TotalConns() > 1 {
		t.Fatalf("пул после серии: acquired=%d total=%d", stats.AcquiredConns(), stats.TotalConns())
	}
}

func TestGuardIntegrationErrorsAreReturned(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result := prepare(ctx, pool, []int64{})
	if result.outcome != prepareFailed || !errors.Is(result.err, ErrNoKeys) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ пустого набора", result.outcome, result.err)
	}
	result = prepare(ctx, pool, []int64{1, 1})
	if result.outcome != prepareFailed || !errors.Is(result.err, ErrDuplicateKey) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ дубликата", result.outcome, result.err)
	}
}
