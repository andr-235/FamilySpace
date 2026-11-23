//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

func (e *setupEnvironment) startDeletionAs(t *testing.T, client *http.Client,
	csrfToken, secret string,
) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"current_password": secret})
	if err != nil {
		t.Fatalf("тело запуска удаления не собрано: %v", err)
	}
	return e.postAs(t, client, "/v1/space/deletion", string(body), csrfToken)
}

func (e *setupEnvironment) cancelDeletionAs(t *testing.T, client *http.Client,
	csrfToken, secret string,
) setupResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"current_password": secret})
	if err != nil {
		t.Fatalf("тело отмены удаления не собрано: %v", err)
	}
	request, err := http.NewRequest(http.MethodDelete, e.server.URL+"/v1/space/deletion",
		strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("запрос DELETE не создан: %v", err)
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	if csrfToken != "" {
		request.Header.Set(session.CSRFHeader, csrfToken)
	}
	return e.do(t, client, request)
}

func (e *setupEnvironment) deletionStatusAs(t *testing.T, client *http.Client) setupResponse {
	t.Helper()
	return e.getAs(t, client, "/v1/space/deletion")
}

// spaceDeletionRow — фактические поля строки spaces.
type spaceDeletionRow struct {
	State             string
	OwnerMembershipID *string
	DeletionStartedAt *time.Time
	PurgeNotBefore    *time.Time
	PurgeEffectiveAt  *time.Time
	PurgeStartedAt    *time.Time
	PurgedAt          *time.Time
	CreatedAt         time.Time
}

func (e *setupEnvironment) readSpaceDeletion(t *testing.T) spaceDeletionRow {
	t.Helper()
	return e.readSpaceDeletionByID(t, e.spaceID(t))
}

func (e *setupEnvironment) readSpaceDeletionByID(t *testing.T, spaceID string) spaceDeletionRow {
	t.Helper()
	var row spaceDeletionRow
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT state, owner_membership_id::text, deletion_started_at, purge_not_before,
		       purge_effective_at, purge_started_at, purged_at, created_at
		FROM spaces WHERE id = $1`, spaceID).Scan(
		&row.State, &row.OwnerMembershipID, &row.DeletionStartedAt, &row.PurgeNotBefore,
		&row.PurgeEffectiveAt, &row.PurgeStartedAt, &row.PurgedAt, &row.CreatedAt,
	)
	if err != nil {
		t.Fatalf("не удалось прочитать состояние удаления пространства: %v", err)
	}
	return row
}

// forceDeletionDue сдвигает плановую дату в прошлое в изолированной схеме:
// тест не ждёт 720 часов и не меняет рабочие данные.
func (e *setupEnvironment) forceDeletionDue(t *testing.T, spaceID string) time.Time {
	t.Helper()
	due := e.clock.Now().UTC().Add(-time.Minute)
	if _, err := e.schema.conn.Exec(testContext(t), `
		UPDATE spaces
		SET deletion_started_at = $2, purge_not_before = $2, purge_effective_at = $2
		WHERE id = $1`, spaceID, due); err != nil {
		t.Fatalf("не удалось приблизить срок очистки: %v", err)
	}
	return due
}

// processDue выполняет один проход планировщика против реального PostgreSQL и
// реального S3-клиента окружения.
func (e *setupEnvironment) processDue(t *testing.T) (int, error) {
	t.Helper()
	return e.deletions.ProcessDue(testContext(t), discardLogger())
}

func (e *setupEnvironment) mustProcessDue(t *testing.T) int {
	t.Helper()
	purged, err := e.processDue(t)
	if err != nil {
		t.Fatalf("проход очистки завершился ошибкой: %v", err)
	}
	return purged
}

// lockSpaceRow удерживает строку пространства в отдельной транзакции и
// возвращает функцию освобождения. Тест доказывает, что сервис ждёт ту же
// блокировку FOR NO KEY UPDATE, а не обходит её.
func (e *setupEnvironment) lockSpaceRow(t *testing.T, spaceID string) func() {
	t.Helper()
	ctx := testContext(t)
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("не удалось получить соединение: %v", err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		conn.Release()
		t.Fatalf("не удалось начать транзакцию блокировки: %v", err)
	}
	var lockedID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM spaces WHERE id = $1 FOR NO KEY UPDATE`,
		spaceID).Scan(&lockedID); err != nil {
		_ = tx.Rollback(ctx)
		conn.Release()
		t.Fatalf("не удалось заблокировать пространство: %v", err)
	}
	return func() {
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("не удалось освободить пространство: %v", err)
		}
		conn.Release()
	}
}

// restartWithExport поднимает новый экземпляр Core API на той же схеме и с тем
// же префиксом бакета: так проверяется продолжение очистки после перезапуска.
func (e *setupEnvironment) restartWithExport(t *testing.T,
	wrap func(*storage.Client) export.ObjectStore,
) *setupEnvironment {
	t.Helper()
	options := export.DefaultOptions()
	options.ObjectKeyPrefix = e.exportPrefix
	return newSetupEnvironmentWith(t, e.schema, 100, e.clock, nil, &exportSetup{
		options:      options,
		wrap:         wrap,
		prefix:       e.exportPrefix,
		attemptLimit: 100,
	})
}

// faultStore оборачивает хранилище и имитирует отказ S3 на выбранном ключе или
// после указанного числа удалений. Он не подменяет PostgreSQL и не меняет
// production-код.
type faultStore struct {
	export.ObjectStore

	mu            sync.Mutex
	deletes       int
	failDeleteFor string
	// failDeleteAfter > 0: удаления после этого числа завершаются отказом.
	failDeleteAfter int
	failList        bool
}

func (f *faultStore) ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	f.mu.Lock()
	fail := f.failList
	f.mu.Unlock()
	if fail {
		return nil, &storage.Error{Kind: storage.FailureUnavailable}
	}
	return f.ObjectStore.ListObjects(ctx, prefix)
}

func (f *faultStore) DeleteObject(ctx context.Context, key string) error {
	f.mu.Lock()
	f.deletes++
	deletes := f.deletes
	target := f.failDeleteFor
	after := f.failDeleteAfter
	f.mu.Unlock()

	if target != "" && key == target {
		return &storage.Error{Kind: storage.FailureUnavailable}
	}
	if after > 0 && deletes > after {
		return &storage.Error{Kind: storage.FailureUnavailable}
	}
	return f.ObjectStore.DeleteObject(ctx, key)
}

func (f *faultStore) setFailDeleteFor(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failDeleteFor = key
}

func (f *faultStore) setFailList(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failList = fail
}

func (f *faultStore) setFailDeleteAfter(after int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failDeleteAfter = after
}

func (f *faultStore) deleteCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deletes
}

func wrapStore(store export.ObjectStore) func(*storage.Client) export.ObjectStore {
	return func(*storage.Client) export.ObjectStore { return store }
}

// objectKeyFor возвращает ключ в приватном префиксе теста для аккаунта.
func (e *setupEnvironment) objectKeyFor(t *testing.T, accountID string) string {
	t.Helper()
	return e.exportPrefix + accountID + "/" + randomSuffix(t)
}

func (e *setupEnvironment) putObject(t *testing.T, key string, content []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.objectStore.PutObject(ctx, key, strings.NewReader(string(content)),
		int64(len(content)), "application/octet-stream"); err != nil {
		t.Fatalf("тестовый объект не загружен: %v", err)
	}
}

func (e *setupEnvironment) objectExists(t *testing.T, key string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	object, err := e.objectStore.GetObject(ctx, key)
	if err != nil {
		if storage.IsNotFound(err) {
			return false
		}
		t.Fatalf("не удалось проверить объект: %v", err)
	}
	_ = object.Body.Close()
	return true
}

func (e *setupEnvironment) countPurgeObjects(t *testing.T, spaceID string) (total, deleted int) {
	t.Helper()
	err := e.schema.conn.QueryRow(testContext(t), `
		SELECT count(*), count(deleted_at)
		FROM purge_objects WHERE space_id = $1`, spaceID).Scan(&total, &deleted)
	if err != nil {
		t.Fatalf("не удалось прочитать манифест purge_objects: %v", err)
	}
	return total, deleted
}

func (e *setupEnvironment) countByTable(t *testing.T, table string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn, "SELECT count(*) FROM "+table)
}

func (e *setupEnvironment) notificationsCountFor(t *testing.T, accountID, kind string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM notifications WHERE account_id = $1 AND kind = $2`, accountID, kind)
}

// countRowsEvent считает события аудита пространства.
func (e *setupEnvironment) countRowsEvent(t *testing.T, event, spaceID string) int {
	t.Helper()
	return countRows(t, testContext(t), e.schema.conn,
		`SELECT count(*) FROM audit_events WHERE event = $1 AND space_id = $2`, event, spaceID)
}

// artifactKeysForSpace возвращает ключи артефактов экспорта участников
// пространства. Ключи читаются до очистки: после purged строк уже нет.
func (e *setupEnvironment) artifactKeysForSpace(t *testing.T, spaceID string) []string {
	t.Helper()
	rows, err := e.schema.conn.Query(testContext(t), `
		SELECT ea.object_key
		FROM export_artifacts ea
		JOIN memberships m ON m.account_id = ea.account_id
		WHERE m.space_id = $1
		ORDER BY ea.object_key`, spaceID)
	if err != nil {
		t.Fatalf("не удалось прочитать ключи артефактов: %v", err)
	}
	defer rows.Close()

	keys := make([]string, 0, 2)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("не удалось прочитать ключ артефакта: %v", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения ключей артефактов: %v", err)
	}
	return keys
}

// forceArtifactExpiry переносит срок артефактов пространства в прошлое. Это
// данные изолированной схемы: тест не ждёт 24 часа и не меняет рабочий стек.
func (e *setupEnvironment) forceArtifactExpiry(t *testing.T, spaceID string) {
	t.Helper()
	now := e.clock.Now().UTC()
	createdAt := now.Add(-48 * time.Hour)
	expiresAt := now.Add(-24 * time.Hour)
	if _, err := e.schema.conn.Exec(testContext(t), `
		UPDATE export_artifacts ea
		SET created_at = $2, expires_at = $3
		FROM memberships m
		WHERE m.account_id = ea.account_id AND m.space_id = $1`,
		spaceID, createdAt, expiresAt); err != nil {
		t.Fatalf("не удалось приблизить срок артефактов: %v", err)
	}
}

// objectCountUnder возвращает число объектов S3 под префиксом.
func (e *setupEnvironment) objectCountUnder(t *testing.T, prefix string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	items, err := e.objectStore.ListObjects(ctx, prefix)
	if err != nil {
		t.Fatalf("не удалось перечислить объекты %q: %v", prefix, err)
	}
	return len(items)
}

// deletionErrorCode читает machine-код ошибки ответа.
func deletionErrorCode(t *testing.T, response setupResponse) string {
	t.Helper()
	code, _ := response.json(t)["code"].(string)
	return code
}

// assertDeletionUnavailable проверяет, что сервис вернул безопасный 503.
func assertDeletionUnavailable(t *testing.T, response setupResponse) {
	t.Helper()
	if response.Status != http.StatusServiceUnavailable {
		t.Fatalf("статус %d, ожидался 503: %s", response.Status, response.string(t))
	}
	body := response.string(t)
	if strings.Contains(body, "postgres://") || strings.Contains(body, "select") {
		t.Fatalf("ответ раскрывает внутренние детали: %s", body)
	}
}

var errExpectedFailure = errors.New("ожидаемый отказ S3")

var _ spacedeletion.ObjectStore = (*faultStore)(nil)
