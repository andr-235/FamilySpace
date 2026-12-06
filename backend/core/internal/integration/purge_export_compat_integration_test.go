//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// advisoryKeyCount возвращает число сессий, удерживающих ключ в текущей базе.
func advisoryKeyCount(t *testing.T, conn *pgx.Conn, key int64) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var count int64
	if err := conn.QueryRow(ctx, `
		SELECT count(*)
		FROM pg_locks
		WHERE locktype = 'advisory'
		  AND objsubid = 1
		  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		  AND ((classid::bigint << 32) | objid::bigint) = $1`, key).Scan(&count); err != nil {
		t.Fatalf("не удалось прочитать pg_locks: %v", err)
	}
	return count
}

// waitAdvisoryKeyHeld ждёт, пока ключ появится в pg_locks. Опрос ограничен
// дедлайном; доказательством служит наблюдаемое состояние PostgreSQL, а не
// фиксированная пауза.
func waitAdvisoryKeyHeld(t *testing.T, conn *pgx.Conn, key int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if advisoryKeyCount(t, conn, key) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("advisory-ключ %d не появился в pg_locks", key)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSpacePurgeTwoInstancesPurgeOnce проверяет сценарий design §13.2.1 №3 для
// двух экземпляров с разными пулами: пока первый проход удерживает блокировку,
// второй получает skipped_purge_lock; разрушительная очистка выполняется ровно
// один раз. Ожидание первого прохода ограничено блокировкой строки spaces.
func TestSpacePurgeTwoInstancesPurgeOnce(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	options := spacedeletion.DefaultOptions()
	if env.exportPrefix != "" {
		options.ObjectPrefix = env.exportPrefix
	}
	secondPool, err := pgxpool.New(context.Background(), env.schema.dsn)
	if err != nil {
		t.Fatalf("второй пул не создан: %s", sanitized(err, env.schema.dsn))
	}
	t.Cleanup(secondPool.Close)
	second := spacedeletion.NewWithOptions(secondPool, env.objectStore, env.clock.Now, options)

	holder := connect(t, env.schema.dsn)
	tx, err := holder.Begin(testContext(t))
	if err != nil {
		t.Fatalf("не удалось открыть транзакцию удержания строки: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(testContext(t), `SELECT id FROM spaces WHERE id = $1 FOR UPDATE`, spaceID); err != nil {
		t.Fatalf("не удалось удержать строку spaces: %v", err)
	}

	first := make(chan spacedeletion.PassResult, 1)
	go func() {
		first <- env.deletions.ProcessPass(context.Background())
	}()

	observer := connect(t, env.schema.dsn)
	waitAdvisoryKeyHeld(t, observer, spacedeletion.PurgeLockKey)

	secondResult := second.ProcessPass(testContext(t))
	if secondResult.Outcome != spacedeletion.OutcomeSkippedPurgeLock {
		t.Fatalf("второй экземпляр: outcome=%q err=%v, ожидался skipped_purge_lock",
			secondResult.Outcome, secondResult.Err)
	}
	if secondResult.Purged != 0 {
		t.Fatalf("второй экземпляр очистил %d пространств", secondResult.Purged)
	}
	if held := advisoryKeyCount(t, observer, spacedeletion.PurgeLockKey); held != 1 {
		t.Fatalf("после пропуска ключ очистки удерживают %d сессий, ожидалась только первая", held)
	}
	if acquired := secondPool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("второй экземпляр удерживает %d соединений после пропуска", acquired)
	}

	if err := tx.Rollback(testContext(t)); err != nil {
		t.Fatalf("не удалось освободить строку spaces: %v", err)
	}

	select {
	case result := <-first:
		if result.Outcome != spacedeletion.OutcomeSucceeded || result.Purged != 1 {
			t.Fatalf("первый экземпляр: outcome=%q purged=%d err=%v",
				result.Outcome, result.Purged, result.Err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("первый проход не завершился после освобождения строки")
	}

	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("состояние после двух экземпляров %q", state)
	}
	if held := advisoryKeyCount(t, observer, spacedeletion.PurgeLockKey); held != 0 {
		t.Fatalf("после очистки ключ удерживают %d сессий", held)
	}
	if count := env.countByTable(t, "accounts"); count != 0 {
		t.Fatalf("после двух экземпляров осталось %d аккаунтов", count)
	}
}

// TestSpacePurgeKeepsExportWindowAndAccountSchedule проверяет сценарий 7.7:
// активное окно экспорта не начинает очистку, артефакт остаётся доступным, а
// срок независимого аккаунта не меняется.
func TestSpacePurgeKeepsExportWindowAndAccountSchedule(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	if response := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}

	expiresAt := env.clock.Now().UTC().Add(spacedeletion.MinRetention + 24*time.Hour).
		Truncate(time.Microsecond)
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE export_artifacts ea
		SET expires_at = $2
		FROM memberships m
		WHERE m.account_id = ea.account_id AND m.space_id = $1`,
		state.SpaceID, expiresAt); err != nil {
		t.Fatalf("не удалось задать срок артефакта: %v", err)
	}

	independentDue := env.clock.Now().UTC().Add(100 * time.Hour).Truncate(time.Microsecond)
	var independentID string
	if err := env.schema.conn.QueryRow(testContext(t), `
		INSERT INTO accounts
			(login, display_name, password_hash, password_changed_at, state, purge_due_at)
		VALUES ('independent', 'Независимый', decode('00', 'hex'), now(), 'pending_deletion', $1)
		RETURNING id::text`, independentDue).Scan(&independentID); err != nil {
		t.Fatalf("не удалось создать независимый аккаунт: %v", err)
	}

	response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)

	if purged := env.mustProcessDue(t); purged != 0 {
		t.Fatalf("очистка обошла окно экспорта: очищено %d", purged)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "pending_deletion" {
		t.Fatalf("состояние до закрытия окна экспорта %q", got)
	}

	keys := env.artifactKeysForSpace(t, state.SpaceID)
	if len(keys) == 0 {
		t.Fatal("у пространства нет артефактов экспорта")
	}
	for _, key := range keys {
		if !env.objectExists(t, key) {
			t.Fatalf("артефакт %q удалён внутри окна экспорта", key)
		}
	}

	var gotDue time.Time
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT purge_due_at FROM accounts WHERE id = $1`, independentID).Scan(&gotDue); err != nil {
		t.Fatalf("не удалось прочитать срок независимого аккаунта: %v", err)
	}
	if !gotDue.Equal(independentDue) {
		t.Fatalf("срок аккаунта изменён: %s, ожидался %s", gotDue, independentDue)
	}
}
