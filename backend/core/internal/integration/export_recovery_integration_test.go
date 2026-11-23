//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/storage"
)

// storeFuncs оборачивает реальный S3-клиент и позволяет точечно подменить
// одну операцию. Неподменённые операции идут в хранилище без изменений.
type storeFuncs struct {
	base   *storage.Client
	put    func(context.Context, string, io.Reader, int64, string) error
	get    func(context.Context, string) (storage.Object, error)
	delete func(context.Context, string) error
	list   func(context.Context, string) ([]storage.ObjectInfo, error)
}

func (s *storeFuncs) PutObject(ctx context.Context, key string, body io.Reader,
	size int64, contentType string,
) error {
	if s.put != nil {
		return s.put(ctx, key, body, size, contentType)
	}
	return s.base.PutObject(ctx, key, body, size, contentType)
}

func (s *storeFuncs) GetObject(ctx context.Context, key string) (storage.Object, error) {
	if s.get != nil {
		return s.get(ctx, key)
	}
	return s.base.GetObject(ctx, key)
}

func (s *storeFuncs) DeleteObject(ctx context.Context, key string) error {
	if s.delete != nil {
		return s.delete(ctx, key)
	}
	return s.base.DeleteObject(ctx, key)
}

func (s *storeFuncs) ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	if s.list != nil {
		return s.list(ctx, prefix)
	}
	return s.base.ListObjects(ctx, prefix)
}

// blockingPutStore ждёт отмены контекста на загрузке: так проверяются срок
// операции и отмена HTTP-запроса без искусственных задержек в коде.
type blockingPutStore struct {
	base     *storage.Client
	started  chan struct{}
	canceled chan struct{}
	once     sync.Once
}

func (s *blockingPutStore) PutObject(ctx context.Context, _ string, _ io.Reader,
	_ int64, _ string,
) error {
	s.once.Do(func() { close(s.started) })
	<-ctx.Done()
	close(s.canceled)
	return ctx.Err()
}

func (s *blockingPutStore) GetObject(ctx context.Context, key string) (storage.Object, error) {
	return s.base.GetObject(ctx, key)
}

func (s *blockingPutStore) DeleteObject(ctx context.Context, key string) error {
	return s.base.DeleteObject(ctx, key)
}

func (s *blockingPutStore) ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	return s.base.ListObjects(ctx, prefix)
}

// limitedReaderBody отдаёт только часть объекта, имитируя обрыв передачи.
type limitedReaderBody struct {
	io.Reader
	io.Closer
}

func newOrphanKey(prefix, accountID string) string {
	return prefix + accountID + "/" + strings.Repeat("a", 32)
}

// TestExportOrphanRemovedAfterFailedInsert воспроизводит падение после
// успешного PutObject, но до INSERT, при недоступном компенсирующем удалении.
// Осиротевший объект не выдаётся по HTTP и удаляется сверкой после перезапуска
// процесса.
func TestExportOrphanRemovedAfterFailedInsert(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var orphanKey string
	store := &storeFuncs{
		base: env.objectStore,
		put: func(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
			if err := env.objectStore.PutObject(ctx, key, body, size, contentType); err != nil {
				return err
			}
			orphanKey = key
			cancel()
			return nil
		},
		delete: func(context.Context, string) error {
			return errors.New("компенсирующее удаление недоступно")
		},
	}
	service := export.NewWithOptions(env.pool, store, env.clock.Now, export.DefaultOptions())
	if _, err := service.Create(ctx, accountID); !errors.Is(err, export.ErrUnavailable) {
		t.Fatalf("Create вернул %v, ожидалась ErrUnavailable", err)
	}
	if orphanKey == "" {
		t.Fatal("загрузка не была выполнена")
	}
	env.readObject(t, orphanKey)

	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`); count != 0 {
		t.Fatalf("отказ INSERT оставил %d строк артефакта", count)
	}

	// Токена не существует, поэтому HTTP-доступ к объекту невозможен.
	unknownToken := strings.Repeat("A", 43)
	if response := env.downloadExportAs(t, env.client, unknownToken); response.Status != http.StatusNotFound {
		t.Fatalf("неизвестный токен вернул %d, ожидался 404", response.Status)
	}

	// Новый экземпляр сервиса имитирует перезапуск Core API.
	restarted := export.NewWithOptions(env.pool, env.objectStore, env.clock.Now, export.DefaultOptions())
	removed, err := restarted.ReconcileOrphans(context.Background())
	if err != nil {
		t.Fatalf("сверка вернула ошибку: %v", err)
	}
	if removed != 1 {
		t.Fatalf("сверка удалила %d объектов, ожидался 1", removed)
	}
	if _, err := env.objectStore.GetObject(context.Background(), orphanKey); !storage.IsNotFound(err) {
		t.Fatalf("осиротевший объект остался: %v", err)
	}
	removed, err = restarted.ReconcileOrphans(context.Background())
	if err != nil || removed != 0 {
		t.Fatalf("повторная сверка: удалено %d, ошибка %v", removed, err)
	}
}

// TestExportReconcileDoesNotDeleteInFlightUpload проверяет гонку между
// созданием архива и сверкой: загрузка уже видна в S3, но INSERT ещё не
// выполнен. Advisory-блокировка не даёт сверке удалить объект.
func TestExportReconcileDoesNotDeleteInFlightUpload(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	putDone := make(chan struct{})
	release := make(chan struct{})
	var orphanKey string
	store := &storeFuncs{
		base: env.objectStore,
		put: func(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
			if err := env.objectStore.PutObject(ctx, key, body, size, contentType); err != nil {
				return err
			}
			orphanKey = key
			close(putDone)
			<-release
			return nil
		},
	}
	service := export.NewWithOptions(env.pool, store, env.clock.Now, export.DefaultOptions())

	type createResult struct {
		created export.Created
		err     error
	}
	result := make(chan createResult, 1)
	go func() {
		created, err := service.Create(context.Background(), accountID)
		result <- createResult{created: created, err: err}
	}()

	select {
	case <-putDone:
	case <-time.After(10 * time.Second):
		t.Fatal("загрузка не началась")
	}

	reconcileDone := make(chan struct{})
	var removed int
	var reconcileErr error
	go func() {
		removed, reconcileErr = service.ReconcileOrphans(context.Background())
		close(reconcileDone)
	}()
	select {
	case <-reconcileDone:
	case <-time.After(10 * time.Second):
		t.Fatal("сверка не завершилась: блокировка не освобождена")
	}
	if reconcileErr != nil {
		t.Fatalf("сверка вернула ошибку: %v", reconcileErr)
	}
	if removed != 0 {
		t.Fatalf("сверка удалила %d объектов незавершённой загрузки", removed)
	}
	env.readObject(t, orphanKey)

	close(release)
	var created createResult
	select {
	case created = <-result:
	case <-time.After(10 * time.Second):
		t.Fatal("создание архива не завершилось")
	}
	if created.err != nil {
		t.Fatalf("создание архива вернуло ошибку: %v", created.err)
	}

	removed, err := service.ReconcileOrphans(context.Background())
	if err != nil || removed != 0 {
		t.Fatalf("сверка после создания: удалено %d, ошибка %v", removed, err)
	}
	if response := env.downloadExportAs(t, env.client, created.created.Token); response.Status != http.StatusOK {
		t.Fatalf("экспорт после сверки не выдан: %d %s", response.Status, response.string(t))
	}
}

// TestExportReconcileRetriesAfterStorageFailure проверяет, что отказ S3 не
// теряет возможность повторной очистки, а объекты вне exports/ не
// затрагиваются.
func TestExportReconcileRetriesAfterStorageFailure(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)
	ctx := testContext(t)

	orphanKey := newOrphanKey(env.exportPrefix, accountID)
	if err := env.objectStore.PutObject(ctx, orphanKey, strings.NewReader("orphan"), 6, "application/zip"); err != nil {
		t.Fatalf("осиротевший объект не создан: %v", err)
	}
	unrelatedKey := newTestObjectKey(t)
	if err := env.objectStore.PutObject(ctx, unrelatedKey, strings.NewReader("unrelated"), 9, "text/plain"); err != nil {
		t.Fatalf("посторонний объект не создан: %v", err)
	}
	t.Cleanup(func() { _ = env.objectStore.DeleteObject(context.Background(), unrelatedKey) })

	var fail atomic.Bool
	fail.Store(true)
	store := &storeFuncs{
		base: env.objectStore,
		list: func(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
			if fail.Load() {
				return nil, errors.New("S3 недоступен")
			}
			return env.objectStore.ListObjects(ctx, prefix)
		},
	}
	service := export.NewWithOptions(env.pool, store, env.clock.Now, export.DefaultOptions())

	removed, err := service.ReconcileOrphans(ctx)
	if err == nil {
		t.Fatal("сверка не вернула ошибку при отказе S3")
	}
	if removed != 0 {
		t.Fatalf("при отказе S3 удалено %d объектов", removed)
	}
	env.readObject(t, orphanKey)

	fail.Store(false)
	removed, err = service.ReconcileOrphans(ctx)
	if err != nil {
		t.Fatalf("повторная сверка вернула ошибку: %v", err)
	}
	if removed != 1 {
		t.Fatalf("повторная сверка удалила %d объектов, ожидался 1", removed)
	}
	if _, err := env.objectStore.GetObject(ctx, orphanKey); !storage.IsNotFound(err) {
		t.Fatalf("осиротевший объект остался: %v", err)
	}
	env.readObject(t, unrelatedKey)

	removed, err = service.ReconcileOrphans(ctx)
	if err != nil || removed != 0 {
		t.Fatalf("третья сверка: удалено %d, ошибка %v", removed, err)
	}
}

// TestExportCreateIsRateLimitedAndRecovers проверяет предел частоты на
// аккаунт, отсутствие постоянной блокировки и независимость второго аккаунта.
func TestExportCreateIsRateLimitedAndRecovers(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	state := env.setupTwoMembers(t)

	for attempt := 1; attempt <= export.CreateAttemptLimit; attempt++ {
		response := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF)
		if response.Status != http.StatusCreated {
			t.Fatalf("попытка %d вернула %d: %s", attempt, response.Status, response.string(t))
		}
	}
	limited := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF)
	if limited.Status != http.StatusTooManyRequests {
		t.Fatalf("превышение предела вернуло %d: %s", limited.Status, limited.string(t))
	}
	if limited.Header.Get("Retry-After") == "" {
		t.Fatal("ответ 429 не содержит Retry-After")
	}
	if code, _ := limited.json(t)["code"].(string); code != "rate_limited" {
		t.Fatalf("код ошибки %q", code)
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts WHERE account_id = $1`, state.OwnerAccount,
	); count != export.CreateAttemptLimit {
		t.Fatalf("после отказа создано %d артефактов", count)
	}

	member := env.createExportAs(t, state.MemberClient, state.MemberCSRF)
	if member.Status != http.StatusCreated {
		t.Fatalf("второй аккаунт ограничен чужим окном: %d %s", member.Status, member.string(t))
	}

	env.clock.Advance(export.CreateAttemptWindow + time.Second)
	if recovered := env.createExportAs(t, state.OwnerClient, state.OwnerCSRF); recovered.Status != http.StatusCreated {
		t.Fatalf("после окна экспорт не восстановлен: %d %s", recovered.Status, recovered.string(t))
	}
}

// TestExportCreateHonoursOperationTimeout проверяет общий срок создания:
// зависшая загрузка завершается отказом, а не удерживает запрос бесконечно.
func TestExportCreateHonoursOperationTimeout(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	store := &blockingPutStore{
		base:     env.objectStore,
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	options := export.DefaultOptions()
	options.CreateTimeout = 150 * time.Millisecond
	service := export.NewWithOptions(env.pool, store, env.clock.Now, options)

	started := time.Now()
	_, err := service.Create(context.Background(), accountID)
	elapsed := time.Since(started)
	if !errors.Is(err, export.ErrUnavailable) {
		t.Fatalf("Create вернул %v, ожидалась ErrUnavailable", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("срок операции не ограничен: %s", elapsed)
	}
	select {
	case <-store.canceled:
	default:
		t.Fatal("загрузка не получила отмену контекста")
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`); count != 0 {
		t.Fatalf("после превышения срока осталось %d строк", count)
	}
}

// TestExportCreateHonoursHTTPContextCancellation проверяет, что отмена
// HTTP-контекста доходит до S3-операции и не создаёт артефакт.
func TestExportCreateHonoursHTTPContextCancellation(t *testing.T) {
	blocking := &blockingPutStore{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	env := newSetupEnvironmentWithExportStore(t, func(base *storage.Client) export.ObjectStore {
		blocking.base = base
		return blocking
	})
	csrfToken := env.setUpOwner(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, env.server.URL+"/v1/export", nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(session.CSRFHeader, csrfToken)

	done := make(chan error, 1)
	go func() {
		reply, err := env.client.Do(request)
		if reply != nil {
			_ = reply.Body.Close()
		}
		done <- err
	}()

	select {
	case <-blocking.started:
	case <-time.After(10 * time.Second):
		t.Fatal("загрузка не началась")
	}
	cancel()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("HTTP-обработчик не завершился после отмены")
	}
	select {
	case <-blocking.canceled:
	case <-time.After(10 * time.Second):
		t.Fatal("S3-операция не получила отмену HTTP-контекста")
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`); count != 0 {
		t.Fatalf("отменённый запрос создал %d артефактов", count)
	}
}

// TestExportTooLargeIsRejected проверяет предсказуемый отказ при превышении
// инженерного предела размера и отсутствие артефакта.
func TestExportTooLargeIsRejected(t *testing.T) {
	options := export.DefaultOptions()
	options.MaxArchiveBytes = 64
	env := newSetupEnvironmentWithExportOptions(t, options)
	csrfToken := env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("превышение размера вернуло %d: %s", response.Status, response.string(t))
	}
	if code, _ := response.json(t)["code"].(string); code != "export_too_large" {
		t.Fatalf("код ошибки %q", code)
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`); count != 0 {
		t.Fatalf("отклонённый экспорт создал %d строк", count)
	}
	objects, err := env.objectStore.ListObjects(testContext(t), env.exportPrefix+accountID+"/")
	if err != nil {
		t.Fatalf("объекты теста не перечислены: %v", err)
	}
	if len(objects) != 0 {
		t.Fatalf("отклонённый экспорт загрузил %d объектов", len(objects))
	}
}

// TestExportNotificationPayloadIsAllowlisted проверяет, что опасный payload,
// записанный в обход контракта, не попадает в архив.
func TestExportNotificationPayloadIsAllowlisted(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	owner := env.readOwner(t)

	malicious := `{
		"reason":"excluded",
		"access":"export_only",
		"purge_due_at":"2026-12-22T10:00:00Z",
		"password":"correct horse battery staple",
		"password_hash":"$argon2id$v=19$m=65536,t=3,p=2$hash",
		"token":"raw-token-value",
		"login":"owner",
		"foreign_account":"0f0e0d0c-0b0a-4908-8706-050403020100",
		"nested":{"secret":"hidden"}
	}`
	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO notifications (account_id, space_id, kind, payload, created_at)
		VALUES ($1, $2, 'membership_excluded', $3::jsonb, now())`,
		owner.AccountID, owner.SpaceID, malicious,
	); err != nil {
		t.Fatalf("уведомление не записано: %v", err)
	}

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", response.Status, response.string(t))
	}
	download := env.downloadExportAs(t, env.client, exportToken(t, response))
	if download.Status != http.StatusOK {
		t.Fatalf("экспорт не скачан: %d %s", download.Status, download.string(t))
	}
	_, account, entries := parseExportArchive(t, download.Body)
	if len(account.Notifications) != 1 {
		t.Fatalf("уведомлений в архиве %d", len(account.Notifications))
	}

	var payload map[string]string
	if err := json.Unmarshal(account.Notifications[0].Payload, &payload); err != nil {
		t.Fatalf("payload уведомления не разобран: %v", err)
	}
	if len(payload) != 3 {
		t.Fatalf("payload содержит %d полей: %v", len(payload), payload)
	}
	if payload["reason"] != "excluded" || payload["access"] != "export_only" ||
		payload["purge_due_at"] != "2026-12-22T10:00:00Z" {
		t.Fatalf("payload потерял разрешённые поля: %v", payload)
	}
	accountJSON := string(entries["account.json"])
	for _, forbidden := range []string{
		"password", "argon2id", "raw-token-value", "foreign_account", "nested", "hidden",
	} {
		if strings.Contains(accountJSON, forbidden) {
			t.Fatalf("account.json содержит запрещённые данные %q", forbidden)
		}
	}
}

// TestExportRejectsTooManyNotifications проверяет предел числа уведомлений:
// аномальная история не загружается в память целиком и не превращается в
// частичный архив.
func TestExportRejectsTooManyNotifications(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	owner := env.readOwner(t)

	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO notifications (account_id, space_id, kind, payload, created_at)
		SELECT $1, $2, 'membership_excluded', '{"reason":"excluded"}'::jsonb, now()
		FROM generate_series(1, 1001)`,
		owner.AccountID, owner.SpaceID,
	); err != nil {
		t.Fatalf("уведомления не записаны: %v", err)
	}

	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("превышение числа уведомлений вернуло %d: %s", response.Status, response.string(t))
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`); count != 0 {
		t.Fatalf("отклонённый экспорт создал %d строк", count)
	}
}

// TestExportRejectsOversizedNotificationPayload проверяет предел размера
// payload: решение принимается по размеру в PostgreSQL до кодирования архива.
func TestExportRejectsOversizedNotificationPayload(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	owner := env.readOwner(t)

	if _, err := env.schema.conn.Exec(testContext(t), `
		INSERT INTO notifications (account_id, space_id, kind, payload, created_at)
		VALUES ($1, $2, 'membership_excluded',
		        jsonb_build_object('reason', repeat('a', 9 * 1024 * 1024)), now())`,
		owner.AccountID, owner.SpaceID,
	); err != nil {
		t.Fatalf("уведомление не записано: %v", err)
	}

	if response := env.createExportAs(t, env.client, csrfToken); response.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("превышение payload вернуло %d: %s", response.Status, response.string(t))
	}
	if count := countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM export_artifacts`); count != 0 {
		t.Fatalf("отклонённый экспорт создал %d строк", count)
	}
}

// TestExportDownloadStopsAtAuthority проверяет TTL и срок полномочий на
// реальном течении времени сервиса, а не правкой строки в PostgreSQL.
func TestExportDownloadStopsAtAuthority(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	created := env.createExportAs(t, env.client, csrfToken)
	if created.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", created.Status, created.string(t))
	}
	ttlToken := exportToken(t, created)
	env.clock.Advance(export.Lifetime + time.Minute)
	if response := env.downloadExportAs(t, env.client, ttlToken); response.Status != http.StatusNotFound {
		t.Fatalf("истёкший TTL вернул %d, ожидался 404", response.Status)
	}

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE accounts SET state = 'pending_deletion', purge_due_at = $2
		WHERE id = $1`, accountID, env.clock.Now().Add(time.Hour),
	); err != nil {
		t.Fatalf("срок аккаунта не установлен: %v", err)
	}
	limited := env.createExportAs(t, env.client, csrfToken)
	if limited.Status != http.StatusCreated {
		t.Fatalf("экспорт со сроком аккаунта не создан: %d %s", limited.Status, limited.string(t))
	}
	authorityToken := exportToken(t, limited)
	env.clock.Advance(2 * time.Hour)
	if response := env.downloadExportAs(t, env.client, authorityToken); response.Status != http.StatusNotFound {
		t.Fatalf("после срока полномочий получен %d, ожидался 404", response.Status)
	}
	if row := env.artifactByToken(t, authorityToken); row.State != "ready" || row.DownloadedAt != nil {
		t.Fatalf("отказ после срока изменил артефакт: %q", row.State)
	}
}

// TestExportPartialDownloadConsumesToken проверяет обрыв передачи: клиент
// видит неполный ответ, токен уже израсходован, повторное скачивание невозможно.
func TestExportPartialDownloadConsumesToken(t *testing.T) {
	store := &storeFuncs{}
	env := newSetupEnvironmentWithExportStore(t, func(base *storage.Client) export.ObjectStore {
		store.base = base
		store.get = func(ctx context.Context, key string) (storage.Object, error) {
			object, err := base.GetObject(ctx, key)
			if err != nil {
				return storage.Object{}, err
			}
			truncated := object.Size - 10
			if truncated < 1 {
				truncated = 1
			}
			return storage.Object{
				Body: &limitedReaderBody{
					Reader: io.LimitReader(object.Body, truncated),
					Closer: object.Body,
				},
				Size:     object.Size,
				MimeType: object.MimeType,
			}, nil
		}
		return store
	})
	csrfToken := env.setUpOwner(t)

	response := env.createExportAs(t, env.client, csrfToken)
	if response.Status != http.StatusCreated {
		t.Fatalf("экспорт не создан: %d %s", response.Status, response.string(t))
	}
	token := exportToken(t, response)

	request, err := http.NewRequest(http.MethodGet, env.server.URL+"/v1/export/"+token, nil)
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	reply, err := env.client.Do(request)
	if err != nil {
		t.Fatalf("запрос не выполнен: %v", err)
	}
	_, readErr := io.ReadAll(reply.Body)
	_ = reply.Body.Close()
	if readErr == nil {
		t.Fatal("клиент не обнаружил неполную передачу")
	}

	if row := env.artifactByToken(t, token); row.State != "downloaded" || row.DownloadedAt == nil {
		t.Fatalf("обрыв передачи не погасил токен: %q", row.State)
	}
	if second := env.downloadExportAs(t, env.client, token); second.Status != http.StatusNotFound {
		t.Fatalf("повторное скачивание после обрыва вернуло %d", second.Status)
	}
	if !strings.Contains(env.logs.String(), "экспорт передан не полностью") {
		t.Fatal("журнал не фиксирует неполную передачу")
	}
}
