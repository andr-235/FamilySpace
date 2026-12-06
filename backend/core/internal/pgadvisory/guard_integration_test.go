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

// acquireForTest освобождает Guard при завершении теста, в том числе после
// t.Fatalf: иначе pool.Close в Cleanup ждёт возврата соединения и весь прогон
// зависает до таймаута пакета.
func acquireForTest(t *testing.T, pool *pgxpool.Pool, keys ...int64) AcquireResult {
	t.Helper()
	result := Acquire(context.Background(), pool, keys...)
	if result.Guard != nil {
		t.Cleanup(func() {
			if report := result.Guard.Release(); !report.OK {
				t.Logf("cleanup Release: %+v", report)
			}
		})
	}
	return result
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

func guardPID(t *testing.T, g *Guard) int64 {
	t.Helper()
	var pid int64
	if err := g.inner.conn.queryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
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

func tryLock(ctx context.Context, conn interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, key int64) (bool, error) {
	var locked bool
	err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked)
	return locked, err
}

func unlockKey(ctx context.Context, conn interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, key int64) (bool, error) {
	var unlocked bool
	err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, key).Scan(&unlocked)
	return unlocked, err
}

func unlockOnDedicated(ctx context.Context, conn dedicatedConn, key int64) (bool, error) {
	var unlocked bool
	err := conn.queryRow(ctx, unlockLockSQL, key).Scan(&unlocked)
	return unlocked, err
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

func requireLockOnPID(t *testing.T, observer *pgx.Conn, pid, key int64) {
	t.Helper()
	count, err := lockCountForPIDKey(context.Background(), observer, pid, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks")
	}
	if count == 0 {
		t.Fatalf("key=%d отсутствует на pid=%d", key, pid)
	}
}

func requireNoLockOnPID(t *testing.T, observer *pgx.Conn, pid, key int64) {
	t.Helper()
	count, err := lockCountForPIDKey(context.Background(), observer, pid, key)
	if err != nil {
		t.Fatal("не удалось прочитать pg_locks")
	}
	if count != 0 {
		t.Fatalf("key=%d неожиданно удерживается pid=%d (count=%d)", key, pid, count)
	}
}

func requireKeysAvailable(t *testing.T, observer *pgx.Conn, keys []int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, key := range keys {
		locked, err := tryLock(ctx, observer, key)
		if err != nil || !locked {
			t.Fatalf("key=%d недоступен после Release: locked=%v err=%v", key, locked, err)
		}
		unlocked, err := unlockKey(ctx, observer, key)
		if err != nil || !unlocked {
			t.Fatalf("key=%d не освобождён наблюдателем: unlocked=%v err=%v", key, unlocked, err)
		}
	}
}

func integrationServerVersion(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var version string
	if err := conn.QueryRow(context.Background(), `SELECT version()`).Scan(&version); err != nil {
		t.Fatal("не удалось прочитать версию PostgreSQL")
	}
	return version
}

func TestGuardIntegrationCleanConnection(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	t.Logf("postgres: %s", integrationServerVersion(t, observer))

	keys := []int64{testKey(t), testKey(t)}
	result := acquireForTest(t, pool, keys...)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидался успешный захват", result.Outcome, result.Err)
	}
	pid := guardPID(t, result.Guard)
	for _, key := range keys {
		requireLockOnPID(t, observer, pid, key)
	}

	report := result.Guard.Release()
	if !report.OK {
		t.Fatalf("Release = %+v", report)
	}
	for _, key := range keys {
		requireNoLockOnPID(t, observer, pid, key)
	}
	requireKeysAvailable(t, observer, keys)
	if pool.Stat().AcquiredConns() != 0 {
		t.Fatalf("pool acquired=%d после Release", pool.Stat().AcquiredConns())
	}
}

func TestGuardIntegrationOtherConnectionCannotAcquire(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	other := observerConn(t, dsn)
	observer := observerConn(t, dsn)

	keys := []int64{testKey(t), testKey(t)}
	result := acquireForTest(t, pool, keys...)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v", result.Outcome, result.Err)
	}
	pid := guardPID(t, result.Guard)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, key := range keys {
		locked, err := tryLock(ctx, other, key)
		if err != nil {
			t.Fatalf("key=%d: %v", key, err)
		}
		if locked {
			t.Fatalf("другое соединение захватило key=%d при живом Guard pid=%d", key, pid)
		}
	}

	firstRelease := result.Guard.Release()
	secondRelease := result.Guard.Release()
	if !firstRelease.OK || !secondRelease.OK {
		t.Fatalf("Release = %+v / %+v", firstRelease, secondRelease)
	}
	requireKeysAvailable(t, observer, keys)
	if pool.Stat().AcquiredConns() != 0 {
		t.Fatalf("pool acquired=%d после Release", pool.Stat().AcquiredConns())
	}
}

func TestGuardIntegrationFirstKeyBusy(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	external := observerConn(t, dsn)
	observer := observerConn(t, dsn)
	key1 := testKey(t)
	key2 := testKey(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if locked, err := tryLock(ctx, external, key1); err != nil || !locked {
		t.Fatalf("внешняя блокировка key1 не захвачена: locked=%v err=%v", locked, err)
	}
	externalPID := backendPID(t, external)

	result := acquireForTest(t, pool, key1, key2)
	if result.Outcome != AcquireBusy || !result.Busy || result.Key != key1 || !result.HasKey {
		t.Fatalf("result=%+v, ожидался Busy key1", result)
	}
	if result.Guard != nil {
		t.Fatal("Guard создан при занятом первом ключе")
	}
	requireLockOnPID(t, observer, externalPID, key1)
	if pool.Stat().AcquiredConns() != 0 {
		t.Fatalf("pool acquired=%d после Busy", pool.Stat().AcquiredConns())
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение пула для проверки")
	}
	pid := backendPID(t, conn)
	requireNoLockOnPID(t, observer, pid, key1)
	requireNoLockOnPID(t, observer, pid, key2)
	conn.Release()
	if unlocked, err := unlockKey(ctx, external, key1); err != nil || !unlocked {
		t.Fatalf("внешняя блокировка key1 не освобождена: unlocked=%v err=%v", unlocked, err)
	}
	t.Logf("postgres: key1 удерживался pid=%d; Guard вернул Busy и не содержал key2", externalPID)
}

func TestGuardIntegrationSecondKeyBusy(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	external := observerConn(t, dsn)
	observer := observerConn(t, dsn)
	key1 := testKey(t)
	key2 := testKey(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if locked, err := tryLock(ctx, external, key2); err != nil || !locked {
		t.Fatalf("внешняя блокировка key2 не захвачена: locked=%v err=%v", locked, err)
	}
	externalPID := backendPID(t, external)

	result := acquireForTest(t, pool, key1, key2)
	if result.Outcome != AcquireBusy || result.Key != key2 || result.Release == nil || !result.Release.OK {
		t.Fatalf("result=%+v, ожидался Busy key2 с успешным освобождением key1", result)
	}
	if result.Guard != nil {
		t.Fatal("Guard создан при занятом втором ключе")
	}
	requireLockOnPID(t, observer, externalPID, key2)
	if pool.Stat().AcquiredConns() != 0 {
		t.Fatalf("pool acquired=%d после частичного захвата", pool.Stat().AcquiredConns())
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение пула для проверки")
	}
	pid := backendPID(t, conn)
	requireNoLockOnPID(t, observer, pid, key1)
	requireNoLockOnPID(t, observer, pid, key2)
	conn.Release()

	// После освобождения внешней блокировки второй ключ доступен.
	if unlocked, err := unlockKey(ctx, external, key2); err != nil || !unlocked {
		t.Fatalf("внешняя блокировка key2 не освобождена: unlocked=%v err=%v", unlocked, err)
	}
	next := acquireForTest(t, pool, key1, key2)
	if next.Outcome != AcquireAcquired || next.Guard == nil {
		t.Fatalf("повторный Acquire: outcome=%v err=%v", next.Outcome, next.Err)
	}
	if report := next.Guard.Release(); !report.OK {
		t.Fatalf("Release = %+v", report)
	}
	t.Logf("postgres: key2 удерживался pid=%d; key1 освобождён до возврата соединения", externalPID)
}

func TestGuardIntegrationRealUnlockFalse(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	key1 := testKey(t)
	key2 := testKey(t)

	result := acquireForTest(t, pool, key1, key2)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v", result.Outcome, result.Err)
	}
	pid := guardPID(t, result.Guard)

	// Тестовый хук: освобождаем последний учтённый ключ напрямую через
	// внутреннее соединение Guard. Production API физическое соединение не
	// отдаёт. Release должен увидеть реальный false.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlocked, err := unlockOnDedicated(ctx, result.Guard.inner.conn, key2)
	if err != nil || !unlocked {
		t.Fatalf("тестовое освобождение key2 не выполнено: unlocked=%v err=%v", unlocked, err)
	}
	requireNoLockOnPID(t, observer, pid, key2)
	requireLockOnPID(t, observer, pid, key1)

	report := result.Guard.Release()
	if report.OK || !report.UnlockFalse || !report.Excluded {
		t.Fatalf("Release = %+v, ожидался UnlockFalse с исключением", report)
	}
	if report.FailedKey != key2 || !report.HasFailedKey {
		t.Fatalf("FailedKey=%d Has=%v, ожидался key2", report.FailedKey, report.HasFailedKey)
	}
	if pool.Stat().AcquiredConns() != 0 {
		t.Fatalf("pool acquired=%d после исключения", pool.Stat().AcquiredConns())
	}

	waitSessionGone(t, observer, pid)
	waitLockGoneForPID(t, observer, pid, key1)
	requireKeysAvailable(t, observer, []int64{key1, key2})
	t.Logf("postgres: pg_advisory_unlock(key2) вернул false; pid=%d исключён, key1 снят завершением сессии", pid)
}

func TestGuardIntegrationConcurrentOwnership(t *testing.T) {
	dsn := integrationDSN(t)
	poolA := integrationPool(t, dsn, 1)
	poolB := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)
	keys := []int64{testKey(t), testKey(t)}

	first := acquireForTest(t, poolA, keys...)
	if first.Outcome != AcquireAcquired || first.Guard == nil {
		t.Fatalf("A: outcome=%v err=%v", first.Outcome, first.Err)
	}
	pidA := guardPID(t, first.Guard)

	second := acquireForTest(t, poolB, keys...)
	if second.Outcome != AcquireBusy || second.Guard != nil || second.Key != keys[0] {
		t.Fatalf("B: result=%+v, ожидался Busy по первому ключу", second)
	}
	for _, key := range keys {
		requireLockOnPID(t, observer, pidA, key)
	}

	if report := first.Guard.Release(); !report.OK {
		t.Fatalf("A Release = %+v", report)
	}
	next := acquireForTest(t, poolB, keys...)
	if next.Outcome != AcquireAcquired || next.Guard == nil {
		t.Fatalf("B после Release A: outcome=%v err=%v", next.Outcome, next.Err)
	}
	if report := next.Guard.Release(); !report.OK {
		t.Fatalf("B Release = %+v", report)
	}
	t.Logf("postgres: одновременное владение исключено; порядок ключей %v сохранён", keys)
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
	if locked, err := tryLock(ctx, conn, key); err != nil || !locked {
		conn.Release()
		t.Fatalf("не удалось захватить тестовую блокировку: locked=%v err=%v", locked, err)
	}
	// Намеренное возвращение A в пул без unlock воспроизводит дефект.
	conn.Release()

	requireLockOnPID(t, observer, pidA, key)

	result := acquireForTest(t, pool, key)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось чистое второе соединение", result.Outcome, result.Err)
	}
	if result.Attempts != 2 {
		t.Fatalf("attempts=%d, ожидалось две попытки", result.Attempts)
	}
	if len(result.CloseReports) != 1 || result.CloseReports[0].Err != nil {
		t.Fatalf("CloseReport = %v, ожидался один успешный Close", result.CloseReports)
	}

	pidB := guardPID(t, result.Guard)
	if pidB == pidA {
		t.Fatalf("второе соединение имеет тот же PID %d: физическое соединение не заменено", pidB)
	}
	// B — новое физическое соединение и законный владелец ключа; наследование
	// остатка от A доказывается тем, что A исключён и его блокировка исчезла.
	requireLockOnPID(t, observer, pidB, key)

	if report := result.Guard.Release(); !report.OK {
		t.Fatalf("Release = %+v", report)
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
	for conn, key := range map[*pgxpool.Conn]int64{first: keyA, second: keyB} {
		if locked, err := tryLock(ctx, conn, key); err != nil || !locked {
			first.Release()
			second.Release()
			t.Fatalf("не удалось захватить тестовую блокировку: locked=%v err=%v", locked, err)
		}
	}
	first.Release()
	second.Release()

	result := acquireForTest(t, pool, keys...)
	if result.Outcome != AcquireUnknown || result.Guard != nil {
		t.Fatalf("outcome=%v guard=%v, ожидался Unknown без Guard", result.Outcome, result.Guard)
	}
	if result.Attempts != 2 || len(result.CloseReports) != 2 {
		t.Fatalf("attempts=%d reports=%d, ожидались две попытки и два исключения", result.Attempts, len(result.CloseReports))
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
		if locked, err := tryLock(ctx, conn, key); err != nil || !locked {
			conn.Release()
			t.Fatalf("повторный захват %d не выполнен: locked=%v err=%v", i+1, locked, err)
		}
	}
	conn.Release()

	requireLockOnPID(t, observer, pidA, key)

	result := acquireForTest(t, pool, key)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидалось исключение и чистое второе соединение", result.Outcome, result.Err)
	}
	if result.Attempts != 2 || len(result.CloseReports) != 1 {
		t.Fatalf("attempts=%d reports=%d, ожидалось одно исключение", result.Attempts, len(result.CloseReports))
	}
	if report := result.Guard.Release(); !report.OK {
		t.Fatalf("Release = %+v", report)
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
	if locked, err := tryLock(ctx, foreign, key); err != nil || !locked {
		t.Fatalf("чужое соединение не захватило ключ: locked=%v err=%v", locked, err)
	}

	result := acquireForTest(t, pool, key)
	if result.Outcome != AcquireBusy || result.Guard != nil || result.Key != key {
		t.Fatalf("result=%+v, ожидался Busy по чужому ключу", result)
	}
	requireLockOnPID(t, observer, foreignPID, key)

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal("не удалось получить соединение пула")
	}
	guardPIDValue := backendPID(t, conn)
	requireNoLockOnPID(t, observer, guardPIDValue, key)
	conn.Release()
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
		if locked, err := tryLock(ctx, conn, key); err != nil || !locked {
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
		if unlocked, err := unlockKey(ctx, conn, key); err != nil || !unlocked {
			t.Fatalf("unlock key=%d не выполнен: unlocked=%v err=%v", key, unlocked, err)
		}
	}

	// Пара int4/int4 имеет objsubid = 2 и не должна смешиваться с bigint.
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
	if locked, err := tryLock(ctx, conn, otherKey); err != nil || !locked {
		t.Fatalf("дополнительный ключ не захвачен: locked=%v err=%v", locked, err)
	}
	otherCount, err := checkResidualLocks(ctx, directDedicated{conn: conn}, keys)
	if err != nil {
		t.Fatalf("проверка набора с лишним ключом не выполнена: %v", err)
	}
	if otherCount != 0 {
		t.Fatalf("непереданный ключ принят за остаток проверяемого набора: count=%d", otherCount)
	}
	if unlocked, err := unlockKey(ctx, conn, otherKey); err != nil || !unlocked {
		t.Fatalf("дополнительный ключ не освобождён: unlocked=%v err=%v", unlocked, err)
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
		if locked, err := tryLock(ctx, conn, key); err != nil || !locked {
			conn.Release()
			cancel()
			t.Fatalf("прогон %d: блокировка не захвачена: locked=%v err=%v", run, locked, err)
		}
		conn.Release()
		cancel()

		result := acquireForTest(t, pool, key)
		if result.Outcome != AcquireAcquired || result.Guard == nil {
			t.Fatalf("прогон %d: outcome=%v err=%v", run, result.Outcome, result.Err)
		}
		if result.Attempts != 2 || len(result.CloseReports) != 1 {
			t.Fatalf("прогон %d: attempts=%d reports=%d", run, result.Attempts, len(result.CloseReports))
		}
		if report := result.Guard.Release(); !report.OK {
			t.Fatalf("прогон %d: Release=%+v", run, report)
		}
		waitSessionGone(t, observer, pid)
		waitLockGoneForPID(t, observer, pid, key)
	}

	stats := pool.Stat()
	if stats.AcquiredConns() != 0 || stats.TotalConns() > 1 {
		t.Fatalf("пул после серии: acquired=%d total=%d", stats.AcquiredConns(), stats.TotalConns())
	}
}

// TestGuardIntegrationConnectionLossExcludesOwnedConnection проверяет
// сценарий §13.2.1 №19 на реальном PostgreSQL: потеря сессии не оставляет
// ключей, соединение исключается из пула, повторный захват доступен.
func TestGuardIntegrationConnectionLossExcludesOwnedConnection(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	observer := observerConn(t, dsn)

	key := testKey(t)
	result := acquireForTest(t, pool, key)
	if result.Outcome != AcquireAcquired || result.Guard == nil {
		t.Fatalf("outcome=%v err=%v, ожидался успешный захват", result.Outcome, result.Err)
	}
	pid := guardPID(t, result.Guard)
	requireLockOnPID(t, observer, pid, key)

	var terminated bool
	if err := observer.QueryRow(context.Background(),
		`SELECT pg_terminate_backend($1)`, pid).Scan(&terminated); err != nil {
		t.Fatalf("не удалось завершить сессию Guard: %v", err)
	}
	if !terminated {
		t.Fatal("pg_terminate_backend не завершил сессию Guard")
	}
	waitSessionGone(t, observer, pid)

	report := result.Guard.Release()
	if report.OK || !report.Excluded {
		t.Fatalf("Release после потери соединения: %+v, ожидался безопасный отказ с исключением", report)
	}
	requireKeysAvailable(t, observer, []int64{key})
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("пул удерживает %d соединений после исключения", acquired)
	}

	retry := acquireForTest(t, pool, key)
	if retry.Outcome != AcquireAcquired || retry.Guard == nil {
		t.Fatalf("повторный захват после потери: outcome=%v err=%v", retry.Outcome, retry.Err)
	}
	if report := retry.Guard.Release(); !report.OK {
		t.Fatalf("повторный Release: %+v", report)
	}
}

func TestGuardIntegrationErrorsAreReturned(t *testing.T) {
	dsn := integrationDSN(t)
	pool := integrationPool(t, dsn, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result := Acquire(ctx, pool)
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, ErrNoKeys) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ пустого набора", result.Outcome, result.Err)
	}
	result = Acquire(ctx, pool, 1, 1)
	if result.Outcome != AcquireFailed || !errors.Is(result.Err, ErrDuplicateKey) {
		t.Fatalf("outcome=%v err=%v, ожидался отказ дубликата", result.Outcome, result.Err)
	}
}
