//go:build integration

package integration

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	integrationRetryWatchdog = 15 * time.Second
	integrationNoArmWindow   = 500 * time.Millisecond
	retryExhaustedEventName  = "space_purge_retry_exhausted"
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
