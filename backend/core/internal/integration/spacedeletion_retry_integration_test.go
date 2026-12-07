//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	integrationRetryWatchdog = 15 * time.Second
	integrationNoArmWindow   = 500 * time.Millisecond
	retryExhaustedEventName  = "space_purge_retry_exhausted"
	passFinishedEventName    = "space_purge_pass_finished"
	passSkippedEventName     = "space_purge_pass_skipped"
	passIncompleteEventName  = "space_purge_incomplete"
	passStartedEventName     = "space_purge_pass_started"
)

// managedRunTimers повторяет контракт production-таймеров цикла Run, но
// срабатывания задаёт тест. Retry возвращает nil, пока таймер не взведён.
type managedRunTimers struct {
	mu      sync.Mutex
	tickC   chan time.Time
	retryC  chan time.Time
	armedCh chan time.Duration
	armed   bool
	stopped bool
	delays  []time.Duration
}

func newManagedRunTimers() *managedRunTimers {
	return &managedRunTimers{
		tickC:   make(chan time.Time, 8),
		retryC:  make(chan time.Time, 8),
		armedCh: make(chan time.Duration, 8),
	}
}

func (m *managedRunTimers) Tick() <-chan time.Time { return m.tickC }

func (m *managedRunTimers) Retry() <-chan time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.armed {
		return nil
	}
	return m.retryC
}

func (m *managedRunTimers) ArmRetry(delay time.Duration) {
	m.mu.Lock()
	m.armed = true
	m.delays = append(m.delays, delay)
	m.mu.Unlock()
	m.armedCh <- delay
}

func (m *managedRunTimers) StopRetry() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.armed = false
}

func (m *managedRunTimers) Stop() {
	m.StopRetry()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
}

func (m *managedRunTimers) nextArm(t *testing.T) time.Duration {
	t.Helper()
	select {
	case delay := <-m.armedCh:
		return delay
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("Retry-таймер не взведён")
		return 0
	}
}

func (m *managedRunTimers) expectNoArm(t *testing.T) {
	t.Helper()
	select {
	case delay := <-m.armedCh:
		t.Fatalf("неожиданно взведён Retry-таймер через %s", delay)
	case <-time.After(integrationNoArmWindow):
	}
}

func (m *managedRunTimers) fireRetry(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	armed := m.armed
	m.mu.Unlock()
	if !armed {
		t.Fatal("Retry-таймер не взведён перед срабатыванием")
	}
	select {
	case m.retryC <- time.Now():
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("цикл Run не принял событие Retry")
	}
}

func (m *managedRunTimers) fireTick(t *testing.T) {
	t.Helper()
	select {
	case m.tickC <- time.Now():
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("цикл Run не принял событие Tick")
	}
}

func (m *managedRunTimers) isStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

func (m *managedRunTimers) isArmed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.armed
}

func (m *managedRunTimers) delaySnapshot() []time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]time.Duration(nil), m.delays...)
}

// countingObjectStore считает перечисления S3. На повторяемом проходе по
// реальному purging-пространству с двумя участниками первый вызов завершается
// отказом, поэтому счётчик позволяет дождаться завершения прохода без
// sleep-эвристик.
type countingObjectStore struct {
	*faultStore
	lists *atomic.Int32
}

func (s *countingObjectStore) ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	s.lists.Add(1)
	return s.faultStore.ListObjects(ctx, prefix)
}

// waitListCalls ждёт ровно указанное число перечислений S3. Превышение означает
// лишний проход и немедленно роняет тест.
func waitListCalls(t *testing.T, calls *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(integrationRetryWatchdog)
	for calls.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("перечислений S3 = %d, ожидалось %d", calls.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := calls.Load(); got != want {
		t.Fatalf("перечислений S3 = %d, ожидалось ровно %d: лишний проход", got, want)
	}
}

func expectNoListCalls(t *testing.T, calls *atomic.Int32, want int32) {
	t.Helper()
	time.Sleep(integrationNoArmWindow)
	if got := calls.Load(); got != want {
		t.Fatalf("за окно ожидания выполнен лишний проход: перечислений S3 = %d, ожидалось %d", got, want)
	}
}

func waitSpaceState(t *testing.T, env *setupEnvironment, spaceID, want string) {
	t.Helper()
	deadline := time.Now().Add(integrationRetryWatchdog)
	for {
		state := env.readSpaceDeletionByID(t, spaceID).State
		if state == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("состояние пространства %q, ожидалось %q", state, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// assertPurgedRows проверяет реальное завершение физической очистки в
// PostgreSQL: терминальная строка пространства и отсутствие связанных строк.
func assertPurgedRows(t *testing.T, env *setupEnvironment, spaceID string, accountIDs ...string) {
	t.Helper()
	ctx := testContext(t)
	row := env.readSpaceDeletionByID(t, spaceID)
	if row.State != "purged" || row.PurgedAt == nil {
		t.Fatalf("пространство не очищено: state=%q purged_at=%v", row.State, row.PurgedAt)
	}
	for _, query := range []string{
		`SELECT count(*) FROM memberships WHERE space_id = $1`,
		`SELECT count(*) FROM purge_objects WHERE space_id = $1`,
	} {
		var count int
		if err := env.schema.conn.QueryRow(ctx, query, spaceID).Scan(&count); err != nil {
			t.Fatalf("не удалось проверить очистку строк: %v", err)
		}
		if count != 0 {
			t.Fatalf("после очистки осталось %d связанных строк по запросу %q", count, query)
		}
	}
	for _, accountID := range accountIDs {
		var count int
		if err := env.schema.conn.QueryRow(ctx,
			`SELECT count(*) FROM accounts WHERE id = $1::uuid`, accountID).Scan(&count); err != nil {
			t.Fatalf("не удалось проверить очистку аккаунта: %v", err)
		}
		if count != 0 {
			t.Fatalf("после очистки остался аккаунт %s", accountID)
		}
	}
}

// parsePurgeLogRecords разбирает записи JSON-журнала. Общий разбор используют
// барьеры, которые отличаются только фильтром события.
func parsePurgeLogRecords(t *testing.T, logs *syncBuffer) []map[string]any {
	t.Helper()

	var records []map[string]any
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("запись журнала не разобрана: %v", err)
		}
		records = append(records, record)
	}
	return records
}

// eventRecords оставляет записи указанного события.
func eventRecords(records []map[string]any, event string) []map[string]any {
	var matched []map[string]any
	for _, record := range records {
		if record["event"] == event {
			matched = append(matched, record)
		}
	}
	return matched
}

// waitEventRecords ждёт нужное число записей события и возвращает их. Это
// детерминированный барьер: в отличие от sleep он завершает тест сразу после
// фактической записи события.
func waitEventRecords(t *testing.T, logs *syncBuffer, event string, want int) []map[string]any {
	t.Helper()

	deadline := time.Now().Add(integrationRetryWatchdog)
	for {
		records := eventRecords(parsePurgeLogRecords(t, logs), event)
		if len(records) >= want {
			return records
		}
		if time.Now().After(deadline) {
			t.Fatalf("событий %s = %d, ожидалось %d: %s",
				event, len(records), want, logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// terminalBarrierState — общее состояние обработчика и его производных
// (WithAttrs/WithGroup): барьер срабатывает ровно один раз на первый
// терминальный проход.
type terminalBarrierState struct {
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

// terminalBarrierHandler останавливает горутину Run внутри терминального
// события первого прохода. К этому моменту processPass уже освободил
// advisory-блокировки (defer сначала вызывает release, затем пишет событие),
// но ещё не вернул результат в цикл. Это позволяет детерминированно проверить
// durable-состояние, пока предыдущий проход удерживается барьером.
type terminalBarrierHandler struct {
	next  slog.Handler
	state *terminalBarrierState
}

func newTerminalBarrierHandler(next slog.Handler) *terminalBarrierHandler {
	return &terminalBarrierHandler{
		next: next,
		state: &terminalBarrierState{
			reached: make(chan struct{}),
			release: make(chan struct{}),
		},
	}
}

func isTerminalPurgeRecord(record slog.Record) bool {
	terminal := false
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key != "event" {
			return true
		}
		switch attr.Value.String() {
		case passFinishedEventName, passSkippedEventName, passIncompleteEventName:
			terminal = true
		}
		return false
	})
	return terminal
}

func (h *terminalBarrierHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *terminalBarrierHandler) Handle(ctx context.Context, record slog.Record) error {
	if isTerminalPurgeRecord(record) {
		blocked := false
		h.state.once.Do(func() {
			blocked = true
			close(h.state.reached)
		})
		if blocked {
			<-h.state.release
		}
	}
	return h.next.Handle(ctx, record)
}

func (h *terminalBarrierHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &terminalBarrierHandler{next: h.next.WithAttrs(attrs), state: h.state}
}

func (h *terminalBarrierHandler) WithGroup(name string) slog.Handler {
	return &terminalBarrierHandler{next: h.next.WithGroup(name), state: h.state}
}

// TestSpacePurgeRunConsumesWakeAfterDurableTransition проверяет потребителя
// сигнала раздела 6 на реальных PostgreSQL и SeaweedFS: после подтверждённого
// COMMIT CheckDue отправляет Wake, и первый же проход production-цикла
// очищает пространство без тика и без ручного прохода.
func TestSpacePurgeRunConsumesWakeAfterDurableTransition(t *testing.T) {
	env := newSetupEnvironmentWithExport(t)
	csrfToken := env.setUpOwner(t)
	spaceID := env.spaceID(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	// Объект под префиксом аккаунта должен быть физически удалён очисткой;
	// без него проверка S3 не доказывала бы удаление связанных данных.
	orphanKey := env.exportPrefix + accountID + "/" + randomSuffix(t)
	env.putObject(t, orphanKey, []byte("space purge wake"))
	if got := env.objectCountUnder(t, env.exportPrefix); got != 1 {
		t.Fatalf("объектов S3 до очистки %d, ожидался 1", got)
	}

	timers := newManagedRunTimers()
	var logs syncBuffer
	barrier := newTerminalBarrierHandler(slog.NewJSONHandler(&logs, nil))
	logger := slog.New(barrier)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.deletions.RunWithManagedTimers(ctx, logger, timers)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(integrationRetryWatchdog):
			t.Fatal("цикл Run не завершился после отмены")
		}
	}
	t.Cleanup(stop)

	var releaseOnce sync.Once
	releaseBarrier := func() {
		releaseOnce.Do(func() { close(barrier.state.release) })
	}
	// Cleanup зарегистрирован после stop, поэтому при аварийном завершении
	// сначала освобождает барьер, а затем останавливает цикл Run.
	t.Cleanup(releaseBarrier)

	// Стартовый проход удерживается барьером на терминальном событии. К этому
	// моменту deferred release() уже освободил advisory-блокировки, но
	// processPass ещё не вернулся в цикл Run. Тик не отправляется, поэтому
	// следующим источником прохода может быть только Wake от CheckDue.
	select {
	case <-barrier.state.reached:
	case <-time.After(integrationRetryWatchdog):
		t.Fatal("стартовый проход не достиг терминального барьера")
	}
	if got := len(eventRecords(parsePurgeLogRecords(t, &logs), passStartedEventName)); got != 1 {
		t.Fatalf("до освобождения барьера начато проходов %d, ожидался 1", got)
	}

	if response := env.startDeletionAs(t, env.client, csrfToken, setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, spaceID)

	// Production CheckDue выполняется, пока предыдущий проход удерживается
	// барьером. Успешный захват advisory-блокировок доказывает, что release()
	// уже выполнен; durable-переход обязан быть виден сразу.
	transitioned, err := env.deletions.CheckDue(testContext(t), spaceID)
	if err != nil {
		t.Fatalf("CheckDue вернул ошибку: %v", err)
	}
	if !transitioned {
		t.Fatal("CheckDue не зафиксировал переход")
	}

	// Переход durable: строка spaces уже в purging, время начала очистки
	// зафиксировано, аудит перехода записан той же транзакцией.
	row := env.readSpaceDeletionByID(t, spaceID)
	if row.State != "purging" || row.PurgeStartedAt == nil || row.PurgeEffectiveAt == nil {
		t.Fatalf("переход не зафиксирован в PostgreSQL: %+v", row)
	}
	if got := env.countRowsEvent(t, "space_purge_started", spaceID); got != 1 {
		t.Fatalf("событий space_purge_started = %d, ожидалось 1", got)
	}

	// Пока барьер держит первый проход, второй проход не начат и физическая
	// очистка не выполнена: Wake ожидает возврата processPass.
	if got := len(eventRecords(parsePurgeLogRecords(t, &logs), passStartedEventName)); got != 1 {
		t.Fatalf("пока проход удерживается барьером, начато проходов %d, ожидался 1", got)
	}
	if got := env.objectCountUnder(t, env.exportPrefix); got != 1 {
		t.Fatalf("пока проход удерживается барьером, объектов S3 %d, ожидался 1", got)
	}

	// Освобождение барьера возвращает processPass; накопленный Wake даёт
	// второй проход, а успешная физическая очистка доказывает, что
	// advisory-блокировки были свободны.
	releaseBarrier()

	// Второй проход запущен именно Wake с Attempt=0: тик не отправлялся,
	// retry не взводился, а записей pass_started ровно две.
	records := waitEventRecords(t, &logs, passStartedEventName, 2)
	if len(records) != 2 {
		t.Fatalf("проходов %d, ожидалось 2 (startup и wake): %+v", len(records), records)
	}
	if records[0]["trigger"] != string(spacedeletion.TriggerStartup) ||
		records[0]["attempt"] != float64(0) {
		t.Fatalf("стартовый проход = %v/%v", records[0]["trigger"], records[0]["attempt"])
	}
	if records[1]["trigger"] != string(spacedeletion.TriggerWake) ||
		records[1]["attempt"] != float64(0) {
		t.Fatalf("второй проход = %v/%v, ожидался wake/0",
			records[1]["trigger"], records[1]["attempt"])
	}

	waitSpaceState(t, env, spaceID, "purged")
	finished := waitEventRecords(t, &logs, passFinishedEventName, 2)
	if len(finished) != 2 {
		t.Fatalf("терминальных событий %d, ожидалось 2: %+v", len(finished), finished)
	}
	// Стартовый проход действительно получил advisory-блокировки и завершился
	// no_work: значит, барьер стоит после реального release, а не после skip.
	if finished[0]["outcome"] != "no_work" {
		t.Fatalf("стартовый проход = outcome %v, ожидалось no_work", finished[0]["outcome"])
	}
	// Второй проход не пропущен из-за блокировки: он действительно очистил
	// новое пространство, о чём свидетельствуют исход и счётчик очистки.
	if finished[1]["outcome"] != "succeeded" || finished[1]["purged"] != float64(1) {
		t.Fatalf("второй проход = outcome %v, purged %v; ожидалось succeeded/1",
			finished[1]["outcome"], finished[1]["purged"])
	}

	// Новое пространство очищено физически: терминальная строка, связанные
	// строки PostgreSQL, аккаунт владельца и объект S3 отсутствуют.
	assertPurgedRows(t, env, spaceID, accountID)
	if got := env.objectCountUnder(t, env.exportPrefix); got != 0 {
		t.Fatalf("после очистки осталось %d объектов S3", got)
	}
	timers.expectNoArm(t)

	stop()
	if !timers.isStopped() {
		t.Fatal("после отмены таймер и тикер не остановлены")
	}
}

// TestSpacePurgeRunExhaustionTickWake проверяет на реальных PostgreSQL и
// SeaweedFS полный сценарий задачи 4.4: исчерпание трёх ускоренных попыток,
// однократное событие, обычные проходы Tick и Wake в Exhausted, завершение
// durable purging после устранения отказа и восстановление бюджета только
// чистым проходом. Таймеры управляемые, поэтому реальные 105 секунд не
// ожидаются.
func TestSpacePurgeRunExhaustionTickWake(t *testing.T) {
	var faults *faultStore
	var listCalls atomic.Int32
	env := newSetupEnvironmentWithExportStore(t, func(client *storage.Client) export.ObjectStore {
		faults = &faultStore{ObjectStore: client, failList: true}
		return &countingObjectStore{faultStore: faults, lists: &listCalls}
	})
	state := env.setupTwoMembers(t)
	if response := env.startDeletionAs(t, state.OwnerClient, state.OwnerCSRF,
		setupTestPassword); response.Status != http.StatusOK {
		t.Fatalf("запуск удаления вернул %d: %s", response.Status, response.string(t))
	}
	env.forceDeletionDue(t, state.SpaceID)

	timers := newManagedRunTimers()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.deletions.RunWithManagedTimers(ctx, logger, timers)
	}()

	// done закрывается только после возврата production-цикла. Это явная
	// проверка завершения созданной горутины, а не вывод из race-теста.
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(integrationRetryWatchdog):
			t.Fatal("цикл Run не завершился после отмены")
		}
	}
	t.Cleanup(stop)

	// Startup/0: реальный переход pending_deletion → purging и первый
	// повторяемый отказ S3.
	if delay := timers.nextArm(t); delay != 15*time.Second {
		t.Fatalf("первый повтор через %s, ожидалось 15s", delay)
	}
	waitListCalls(t, &listCalls, 1)
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
		t.Fatalf("durable-состояние %q, ожидалось purging", got)
	}

	// Три ускоренные попытки с задержками 15/30/60. Четвёртая не взводится.
	for attempt, wantDelay := range []time.Duration{30 * time.Second, 60 * time.Second} {
		timers.fireRetry(t)
		if delay := timers.nextArm(t); delay != wantDelay {
			t.Fatalf("после попытки %d повтор через %s, ожидалось %s", attempt+1, delay, wantDelay)
		}
		waitListCalls(t, &listCalls, int32(attempt+2))
	}
	timers.fireRetry(t)
	waitListCalls(t, &listCalls, 4)
	timers.expectNoArm(t)
	expectNoListCalls(t, &listCalls, 4)

	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
		t.Fatalf("после исчерпания состояние %q, ожидалось purging", got)
	}
	if got := strings.Count(logs.String(), retryExhaustedEventName); got != 1 {
		t.Fatalf("событий %s = %d, ожидалось 1: %s", retryExhaustedEventName, got, logs.String())
	}

	// Tick в Exhausted: обычный проход Attempt = 0, бюджет не пополняется,
	// новый Retry-таймер не появляется, событие не дублируется.
	timers.fireTick(t)
	waitListCalls(t, &listCalls, 5)
	timers.expectNoArm(t)
	expectNoListCalls(t, &listCalls, 5)
	if got := strings.Count(logs.String(), retryExhaustedEventName); got != 1 {
		t.Fatalf("Tick повторил событие исчерпания: %d", got)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
		t.Fatalf("после Tick состояние %q, ожидалось purging", got)
	}

	// Wake в Exhausted: production-сигнал, ровно один обычный проход,
	// бюджет не пополняется.
	env.deletions.SignalPurgeNeededForIntegration()
	waitListCalls(t, &listCalls, 6)
	timers.expectNoArm(t)
	expectNoListCalls(t, &listCalls, 6)
	if got := strings.Count(logs.String(), retryExhaustedEventName); got != 1 {
		t.Fatalf("Wake повторил событие исчерпания: %d", got)
	}
	if got := env.readSpaceDeletionByID(t, state.SpaceID).State; got != "purging" {
		t.Fatalf("после Wake состояние %q, ожидалось purging", got)
	}

	// Устранение причины отказа: обычный Tick завершает физическую очистку.
	faults.setFailList(false)
	timers.fireTick(t)
	waitSpaceState(t, env, state.SpaceID, "purged")
	assertPurgedRows(t, env, state.SpaceID, state.OwnerAccount, state.MemberAccount)
	timers.expectNoArm(t)

	// Бюджет восстановлен только чистым проходом: новый отказ снова начинает
	// серию с 15 секунд. Второе пространство создаётся после purged, потому что
	// схема допускает только одно неочищенное пространство.
	faults.setFailList(true)
	dbCtx := testContext(t)
	secondSpaceID := insertSpace(t, dbCtx, env.schema.conn, "purging")
	secondAccountID := insertAccount(t, dbCtx, env.schema.conn, "retry-check")
	insertActiveMembership(t, dbCtx, env.schema.conn, secondSpaceID, secondAccountID, 1)
	timers.fireTick(t)
	if delay := timers.nextArm(t); delay != 15*time.Second {
		t.Fatalf("после чистого прохода новый повтор через %s, ожидалось 15s", delay)
	}

	wantDelays := []time.Duration{15 * time.Second, 30 * time.Second, 60 * time.Second, 15 * time.Second}
	gotDelays := timers.delaySnapshot()
	if len(gotDelays) != len(wantDelays) {
		t.Fatalf("задержки Retry = %v, ожидалось %v", gotDelays, wantDelays)
	}
	for i := range wantDelays {
		if gotDelays[i] != wantDelays[i] {
			t.Fatalf("задержки Retry = %v, ожидалось %v", gotDelays, wantDelays)
		}
	}
	if got := strings.Count(logs.String(), retryExhaustedEventName); got != 1 {
		t.Fatalf("событий %s = %d, ожидалось 1: %s", retryExhaustedEventName, got, logs.String())
	}

	stop()
	if !timers.isStopped() {
		t.Fatal("после отмены таймер и тикер не остановлены")
	}
	if timers.isArmed() {
		t.Fatal("после отмены остался взведённый Retry-таймер")
	}
	callsAfterStop := listCalls.Load()
	time.Sleep(integrationNoArmWindow)
	if got := listCalls.Load(); got != callsAfterStop {
		t.Fatalf("после отмены выполнен проход: перечислений S3 = %d, было %d", got, callsAfterStop)
	}
}
