//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// blockingListStore удерживает проход внутри перечисления S3, пока тест не
// отменит родительский контекст. Это барьер, а не задержка: доказательством
// служит наблюдение блокировки и последующего освобождения.
type blockingListStore struct {
	export.ObjectStore
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockingListStore) ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-s.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.ObjectStore.ListObjects(ctx, prefix)
}

// waitAdvisoryKeyReleased ждёт исчезновения перечисленных ключей из pg_locks.
// Опрос ограничен дедлайном и опирается на наблюдаемое состояние PostgreSQL.
func waitAdvisoryKeyReleased(t *testing.T, conn *pgx.Conn, keys ...int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		free := true
		for _, key := range keys {
			if advisoryKeyCount(t, conn, key) != 0 {
				free = false
				break
			}
		}
		if free {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("advisory-ключи %v не освобождены", keys)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSpacePurgeCancelDuringActivePassKeepsDurablePurging проверяет D2 на
// реальном PostgreSQL: отмена во время активного прохода (барьер в S3)
// завершает проход, освобождает ключ и соединения, оставляет durable `purging`,
// а новый экземпляр продолжает очистку.
func TestSpacePurgeCancelDuringActivePassKeepsDurablePurging(t *testing.T) {
	store := &blockingListStore{entered: make(chan struct{}), release: make(chan struct{})}
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		store.ObjectStore = client
		return store
	})
	t.Cleanup(func() {
		select {
		case <-store.release:
		default:
			close(store.release)
		}
	})

	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/export вернул %d: %s", response.Status, response.string(t))
	}
	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)
	env.forceArtifactExpiry(t, spaceID)

	observer := connect(t, env.schema.dsn)
	defer func() { _ = observer.Close(context.Background()) }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type result struct {
		purged int
		err    error
	}
	finished := make(chan result, 1)
	go func() {
		purged, err := env.deletions.ProcessDue(ctx, discardLogger())
		finished <- result{purged: purged, err: err}
	}()

	select {
	case <-store.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("проход не дошёл до перечисления S3")
	}
	if held := advisoryKeyCount(t, observer, spacedeletion.PurgeLockKey); held != 1 {
		t.Fatalf("во время активного прохода ключ удерживают %d сессий, ожидалась одна", held)
	}

	cancel()
	select {
	case got := <-finished:
		if got.err == nil {
			t.Fatal("отменённый проход вернул успех")
		}
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("err = %v, ожидалась отмена контекста", got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("проход не завершился после отмены")
	}

	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("после отмены состояние %q, ожидалось purging", state)
	}
	waitAdvisoryKeyReleased(t, observer, spacedeletion.PurgeLockKey)
	if acquired := env.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("после отмены пул удерживает %d соединений", acquired)
	}

	restarted := env.restartWithExport(t, nil)
	if purged := restarted.mustProcessDue(t); purged != 1 {
		t.Fatalf("после перезапуска очищено %d пространств, ожидалось 1", purged)
	}
	if state := restarted.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("после перезапуска состояние %q, ожидалось purged", state)
	}
	if count := restarted.countByTable(t, "accounts"); count != 0 {
		t.Fatalf("после продолжения аккаунтов %d", count)
	}
}
