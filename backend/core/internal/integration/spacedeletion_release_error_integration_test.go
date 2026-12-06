//go:build integration

package integration

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// TestSpaceDeletionStatusKeepsHTTP200OnReleaseFailure проверяет задачу 3.4 на
// уровне HTTP: подтверждённый COMMIT при неподтверждённом освобождении
// advisory-блокировок оставляет ответ 200, не отправляет Wake и не запускает
// физическую очистку. Пространство остаётся durable в purging и очищается
// следующим проходом.
//
// Отчёт освобождения подменяется через интеграционную границу захвата: адаптер
// реального Guard проверяется отдельно, а здесь нужен контракт HTTP-обработчика,
// который ошибку CheckDue не передаёт в ответ.
func TestSpaceDeletionStatusKeepsHTTP200OnReleaseFailure(t *testing.T) {
	gate := make(chan struct{})
	var openGate sync.Once
	releaseGate := func() { openGate.Do(func() { close(gate) }) }
	t.Cleanup(releaseGate)

	var store *gateStore
	env := newSetupEnvironmentWithExportStore(t, func(base *storage.Client) export.ObjectStore {
		store = &gateStore{ObjectStore: base, gate: gate}
		return store
	})

	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	releaseCalls := 0
	spacedeletion.SetAcquireGuardForIntegration(env.deletions,
		func(context.Context) (pgadvisory.AcquireResult, func() pgadvisory.ReleaseReport) {
			return pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired},
				func() pgadvisory.ReleaseReport {
					releaseCalls++
					return pgadvisory.ReleaseReport{
						FailedKey:    spacedeletion.PurgeLockKey,
						HasFailedKey: true,
						UnlockFalse:  true,
						Excluded:     true,
						Reason:       pgadvisory.ReasonAdvisoryUnlockFalse,
					}
				}
		})
	t.Cleanup(func() { spacedeletion.SetAcquireGuardForIntegration(env.deletions, nil) })

	// Задержанная S3-заглушка превращает ошибочное ожидание физической очистки
	// в видимый отказ клиента, а не в зависание теста.
	env.client.Timeout = 5 * time.Second
	response := env.deletionStatusAs(t, env.client)
	if response.Status != http.StatusOK {
		t.Fatalf("GET /v1/space/deletion вернул %d: %s", response.Status, response.string(t))
	}
	if releaseCalls != 1 {
		t.Fatalf("освобождение блокировок вызвано %d раз, ожидался 1", releaseCalls)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purging" {
		t.Fatalf("состояние пространства %q, ожидалось purging", state)
	}
	if got := wakeTokenCount(t, env.deletions); got != 0 {
		t.Fatalf("при ошибке освобождения в канале %d токенов, ожидалось 0", got)
	}
	if lists, deletes := store.calls(); lists != 0 || deletes != 0 {
		t.Fatalf("HTTP-запрос обратился к S3: list=%d delete=%d", lists, deletes)
	}
	if got := env.countRowsEvent(t, "space_purge_started", spaceID); got != 1 {
		t.Fatalf("подтверждённый переход записал %d событий аудита, ожидалось 1", got)
	}
	if got := env.countByTable(t, "accounts"); got == 0 {
		t.Fatal("аккаунты удалены внутри HTTP-запроса")
	}

	// Ошибка освобождения не отменяет durable-переход: штатный Guard следующего
	// прохода очищает пространство без локального токена.
	spacedeletion.SetAcquireGuardForIntegration(env.deletions, nil)
	releaseGate()
	if purged := env.mustProcessDue(t); purged != 1 {
		t.Fatalf("проход после ошибки освобождения очистил %d пространств, ожидалось 1", purged)
	}
	if state := env.readSpaceDeletionByID(t, spaceID).State; state != "purged" {
		t.Fatalf("состояние пространства %q, ожидалось purged", state)
	}
}
