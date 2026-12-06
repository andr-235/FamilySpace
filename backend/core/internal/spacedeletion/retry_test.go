package spacedeletion

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
	"github.com/andr-235/familyspace/core/internal/storage"
)

const harnessWatchdog = 5 * time.Second

// logBuffer — потокобезопасный приёмник журнала: цикл Run пишет из своей
// горутины, а тест читает записи параллельно, поэтому bytes.Buffer без
// синхронизации здесь даёт гонку под -race.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeRunTimers struct {
	t       *testing.T
	mu      sync.Mutex
	tickC   chan time.Time
	retryC  chan time.Time
	armedCh chan time.Duration
	armed   bool
	stopped bool
	delays  []time.Duration
}

func newFakeRunTimers(t *testing.T) *fakeRunTimers {
	t.Helper()
	return &fakeRunTimers{
		t:       t,
		tickC:   make(chan time.Time, 16),
		retryC:  make(chan time.Time, 16),
		armedCh: make(chan time.Duration, 64),
	}
}

func (f *fakeRunTimers) tick() <-chan time.Time { return f.tickC }

func (f *fakeRunTimers) retry() <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.armed {
		return nil
	}
	return f.retryC
}

func (f *fakeRunTimers) armRetry(delay time.Duration) {
	f.mu.Lock()
	f.delays = append(f.delays, delay)
	f.armed = true
	f.mu.Unlock()
	f.armedCh <- delay
}

func (f *fakeRunTimers) stopRetry() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed = false
}

func (f *fakeRunTimers) stop() {
	f.stopRetry()
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
}

func (f *fakeRunTimers) fireRetry() {
	f.mu.Lock()
	armed := f.armed
	f.mu.Unlock()
	if !armed {
		f.t.Fatal("таймер повтора не взведён")
	}
	f.retryC <- time.Time{}
}

// injectRetry доставляет событие повтора независимо от состояния таймера:
// после отмены цикл мог уже снять таймер, а проверить приоритет ctx.Done над
// готовым retry всё равно нужно.
func (f *fakeRunTimers) injectRetry() { f.retryC <- time.Time{} }

func (f *fakeRunTimers) fireTick() { f.tickC <- time.Time{} }

func (f *fakeRunTimers) isStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

func (f *fakeRunTimers) isArmed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.armed
}

func (f *fakeRunTimers) delaySnapshot() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.delays...)
}

type loopCall struct {
	trigger Trigger
	attempt int
	index   int32
}

type loopHarness struct {
	t             *testing.T
	service       *Service
	timers        *fakeRunTimers
	calls         chan loopCall
	done          chan struct{}
	cancel        context.CancelFunc
	concurrent    atomic.Int32
	maxConcurrent atomic.Int32
	passes        atomic.Int32
}

func startLoop(t *testing.T, logger *slog.Logger, script func(loopCall) PassResult) *loopHarness {
	t.Helper()

	service := NewWithOptions(nil, nil, time.Now, Options{Interval: time.Hour})
	timers := newFakeRunTimers(t)
	ctx, cancel := context.WithCancel(context.Background())
	h := &loopHarness{
		t:       t,
		service: service,
		timers:  timers,
		calls:   make(chan loopCall, 64),
		done:    make(chan struct{}),
		cancel:  cancel,
	}

	pass := func(passCtx context.Context, trigger Trigger, attempt int) PassResult {
		current := h.concurrent.Add(1)
		for {
			max := h.maxConcurrent.Load()
			if current <= max || h.maxConcurrent.CompareAndSwap(max, current) {
				break
			}
		}
		defer h.concurrent.Add(-1)

		call := loopCall{trigger: trigger, attempt: attempt, index: h.passes.Add(1)}
		select {
		case h.calls <- call:
		case <-passCtx.Done():
			return PassResult{Outcome: OutcomeCancelled}
		}
		return script(call)
	}

	go func() {
		defer close(h.done)
		service.runLoop(ctx, logger, timers, pass)
	}()
	t.Cleanup(func() {
		cancel()
		h.waitDone()
	})
	return h
}

func (h *loopHarness) waitDone() {
	h.t.Helper()
	select {
	case <-h.done:
	case <-time.After(harnessWatchdog):
		h.t.Fatal("цикл Run не завершился")
	}
}

func (h *loopHarness) nextCall() loopCall {
	h.t.Helper()
	select {
	case call := <-h.calls:
		return call
	case <-time.After(harnessWatchdog):
		h.t.Fatal("не дождались прохода")
		return loopCall{}
	}
}

func (h *loopHarness) nextArm() time.Duration {
	h.t.Helper()
	select {
	case delay := <-h.timers.armedCh:
		return delay
	case <-time.After(harnessWatchdog):
		h.t.Fatal("таймер повтора не взведён")
		return 0
	}
}

func (h *loopHarness) expectNoArm() {
	h.t.Helper()
	select {
	case delay := <-h.timers.armedCh:
		h.t.Fatalf("неожиданно взведён повтор через %s", delay)
	case <-time.After(150 * time.Millisecond):
	}
}

func (h *loopHarness) expectNoCall() {
	h.t.Helper()
	select {
	case call := <-h.calls:
		h.t.Fatalf("неожиданный проход: trigger=%s attempt=%d", call.trigger, call.attempt)
	case <-time.After(150 * time.Millisecond):
	}
}

func retryableResult() PassResult {
	return PassResult{Outcome: OutcomeRetryableFailure}
}

func succeedResult() PassResult {
	return PassResult{Outcome: OutcomeSucceeded, Purged: 1}
}

// retryScenarioState моделирует durable-состояние пространства для
// интеграционного сценария цикла: переход в purging фиксируется один раз, а
// очистка повторяется до устранения причины отказа.
type retryScenarioState struct {
	mu      sync.Mutex
	purging bool
	purged  bool
	failing bool
}

func (s *retryScenarioState) requeue(failing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purging = false
	s.purged = false
	s.failing = failing
}

func (s *retryScenarioState) setFailing(failing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failing = failing
}

func (s *retryScenarioState) snapshot() (purging, purged bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.purging, s.purged
}

// TestRunRetryExhaustionScenario проверяет полный сценарий задачи 4.4 через
// production processPass: три ускоренные попытки, исчерпание, однократное
// событие, обычные проходы Tick и Wake в Exhausted без пополнения бюджета,
// продолжение durable purging и восстановление бюджета только чистым проходом.
func TestRunRetryExhaustionScenario(t *testing.T) {
	t.Parallel()

	const spaceID = "space-retry-scenario"
	state := &retryScenarioState{failing: true}
	steps := &passSteps{
		pendingIDs: func(context.Context) ([]string, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.purging || state.purged {
				return nil, nil
			}
			return []string{spaceID}, nil
		},
		purgingIDs: func(context.Context) ([]string, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if !state.purging {
				return nil, nil
			}
			return []string{spaceID}, nil
		},
		transition: func(context.Context, string) (bool, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.purging || state.purged {
				return false, nil
			}
			state.purging = true
			return true, nil
		},
		purge: func(context.Context, string) (bool, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.failing {
				return false, &storage.Error{Kind: storage.FailureUnavailable}
			}
			state.purging = false
			state.purged = true
			return true, nil
		},
	}

	var logs logBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	service := acquiredService(pgadvisory.ReleaseReport{OK: true}, steps, 0)
	timers := newFakeRunTimers(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	calls := make(chan loopCall, 32)
	var sequence atomic.Int32

	go func() {
		defer close(done)
		service.runLoop(ctx, logger, timers,
			func(passCtx context.Context, trigger Trigger, attempt int) PassResult {
				result := service.processPass(passCtx, trigger, attempt, logger)
				calls <- loopCall{trigger: trigger, attempt: attempt, index: sequence.Add(1)}
				return result
			})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(harnessWatchdog):
			t.Fatal("цикл Run не завершился")
		}
	})

	nextCall := func() loopCall {
		select {
		case call := <-calls:
			return call
		case <-time.After(harnessWatchdog):
			t.Fatal("не дождались прохода")
			return loopCall{}
		}
	}
	nextArm := func() time.Duration {
		select {
		case delay := <-timers.armedCh:
			return delay
		case <-time.After(harnessWatchdog):
			t.Fatal("таймер повтора не взведён")
			return 0
		}
	}
	expectNoArm := func() {
		select {
		case delay := <-timers.armedCh:
			t.Fatalf("неожиданно взведён повтор через %s", delay)
		case <-time.After(150 * time.Millisecond):
		}
	}
	exhaustedEvents := func() []map[string]any {
		var events []map[string]any
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatalf("запись журнала не разобрана: %v", err)
			}
			if record["event"] == retryExhaustedEvent {
				events = append(events, record)
			}
		}
		return events
	}

	if call := nextCall(); call.trigger != TriggerStartup || call.attempt != 0 {
		t.Fatalf("стартовый проход = %s/%d", call.trigger, call.attempt)
	}
	if delay := nextArm(); delay != retryDelayFirst {
		t.Fatalf("первый повтор через %s", delay)
	}

	var attempts []int
	for attempt, wantDelay := range []time.Duration{retryDelaySecond, retryDelayThird} {
		timers.fireRetry()
		call := nextCall()
		if call.trigger != TriggerRetry || call.attempt != attempt+1 {
			t.Fatalf("попытка %d = %s/%d", attempt+1, call.trigger, call.attempt)
		}
		attempts = append(attempts, call.attempt)
		if delay := nextArm(); delay != wantDelay {
			t.Fatalf("задержка перед попыткой %d = %s", attempt+2, delay)
		}
	}
	timers.fireRetry()
	call := nextCall()
	if call.trigger != TriggerRetry || call.attempt != maxRetryAttempts {
		t.Fatalf("третья попытка = %s/%d", call.trigger, call.attempt)
	}
	attempts = append(attempts, call.attempt)
	expectNoArm()
	if want := []int{1, 2, 3}; fmt.Sprint(attempts) != fmt.Sprint(want) {
		t.Fatalf("ускоренные попытки = %v, ожидалось %v", attempts, want)
	}

	events := exhaustedEvents()
	if len(events) != 1 {
		t.Fatalf("событий исчерпания = %d, ожидалось 1: %s", len(events), logs.String())
	}
	allowed := map[string]bool{
		"time": true, "level": true, "msg": true,
		"event": true, "component": true, "attempts": true, "reason": true,
	}
	for field := range events[0] {
		if !allowed[field] {
			t.Fatalf("событие содержит поле вне allowlist: %q", field)
		}
	}
	if got := events[0]["attempts"]; got != float64(maxRetryAttempts) {
		t.Fatalf("attempts = %v, ожидалось %d", got, maxRetryAttempts)
	}
	if got := events[0]["component"]; got != logComponent {
		t.Fatalf("component = %v, ожидалось %q", got, logComponent)
	}
	if reason, ok := events[0]["reason"].(string); !ok || reason == "" {
		t.Fatalf("reason = %v, ожидалась безопасная непустая категория", events[0]["reason"])
	}

	// Tick и Wake в Exhausted дают обычные проходы Attempt = 0 и не взводят
	// таймер; durable-состояние остаётся purging.
	timers.fireTick()
	if call := nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("Tick в Exhausted дал %s/%d", call.trigger, call.attempt)
	}
	expectNoArm()
	service.signalPurgeNeeded()
	if call := nextCall(); call.trigger != TriggerWake || call.attempt != 0 {
		t.Fatalf("Wake в Exhausted дал %s/%d", call.trigger, call.attempt)
	}
	expectNoArm()
	if purging, purged := state.snapshot(); !purging || purged {
		t.Fatalf("после исчерпания состояние purging=%v purged=%v", purging, purged)
	}
	if len(exhaustedEvents()) != 1 {
		t.Fatalf("Tick и Wake повторили событие исчерпания: %s", logs.String())
	}

	// Устранение причины отказа: обычный проход завершает durable purging.
	state.setFailing(false)
	service.signalPurgeNeeded()
	if call := nextCall(); call.trigger != TriggerWake || call.attempt != 0 {
		t.Fatalf("проход восстановления = %s/%d", call.trigger, call.attempt)
	}
	expectNoArm()
	if purging, purged := state.snapshot(); purging || !purged {
		t.Fatalf("после восстановления состояние purging=%v purged=%v", purging, purged)
	}

	// Чистый проход сбросил бюджет: новый отказ снова начинает серию с 15 с.
	state.requeue(true)
	timers.fireTick()
	if call := nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("проход нового эпизода = %s/%d", call.trigger, call.attempt)
	}
	if delay := nextArm(); delay != retryDelayFirst {
		t.Fatalf("после чистого прохода повтор через %s, ожидалось 15s", delay)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(harnessWatchdog):
		t.Fatal("цикл Run не завершился после отмены")
	}
	if !timers.isStopped() {
		t.Fatal("после отмены таймер и тикер не остановлены")
	}
}

func TestRetryDelay(t *testing.T) {
	t.Parallel()

	cases := map[int]time.Duration{
		0:  0,
		1:  15 * time.Second,
		2:  30 * time.Second,
		3:  60 * time.Second,
		4:  0,
		-1: 0,
	}
	for attempt, want := range cases {
		if got := retryDelay(attempt); got != want {
			t.Fatalf("retryDelay(%d) = %s, ожидалось %s", attempt, got, want)
		}
	}
}

func TestRetryTimeCalculations(t *testing.T) {
	t.Parallel()

	pass := DefaultPassTimeout
	backoff := retryDelay(1) + retryDelay(2) + retryDelay(3)
	cleanup := 4 * time.Second
	seriesPasses := time.Duration(maxRetryAttempts + 1)

	if got := seriesPasses*pass + backoff; got != 585*time.Second {
		t.Fatalf("полная серия = %s, ожидалось 9m45s", got)
	}
	if got := time.Duration(maxRetryAttempts)*pass + backoff; got != 465*time.Second {
		t.Fatalf("дополнительная серия = %s, ожидалось 7m45s", got)
	}
	if backoff != 105*time.Second {
		t.Fatalf("суммарный backoff = %s, ожидалось 105s", backoff)
	}
	if got := seriesPasses*pass + backoff + seriesPasses*cleanup; got != 601*time.Second {
		t.Fatalf("серия с четырьмя cleanup = %s, ожидалось 10m01s", got)
	}
	if got := time.Duration(maxRetryAttempts)*pass + backoff +
		time.Duration(maxRetryAttempts)*cleanup; got != 477*time.Second {
		t.Fatalf("дополнительная серия с тремя cleanup = %s, ожидалось 7m57s", got)
	}
}

func TestSafeRetryReason(t *testing.T) {
	t.Parallel()

	cases := []struct {
		result PassResult
		want   string
	}{
		{PassResult{Outcome: OutcomeSkippedPurgeLock}, "purge_lock_busy"},
		{PassResult{Outcome: OutcomeSkippedReconcileLock}, "reconcile_lock_busy"},
		{PassResult{Outcome: OutcomeTimeout}, "pass_timeout"},
		{PassResult{Outcome: OutcomePartial}, "partial_failure"},
		{PassResult{Outcome: OutcomeRetryableFailure}, "partial_failure"},
		{PassResult{Outcome: OutcomeRetryableFailure, CleanupReason: "advisory_unlock_failed"},
			"advisory_unlock_failed"},
	}
	for _, test := range cases {
		if got := safeRetryReason(test.result); got != test.want {
			t.Fatalf("safeRetryReason(%s) = %q, ожидалось %q",
				test.result.Outcome, got, test.want)
		}
	}
}

func TestRunOutcomeRetryPolicy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		outcome   Outcome
		retryable bool
	}{
		{OutcomeNoWork, false},
		{OutcomeSucceeded, false},
		{OutcomePartial, true},
		{OutcomeSkippedPurgeLock, true},
		{OutcomeSkippedReconcileLock, true},
		{OutcomeRetryableFailure, true},
		{OutcomeTimeout, true},
		{OutcomeCancelled, false},
		{OutcomePermanentFailure, false},
	}

	for _, test := range cases {
		test := test
		t.Run(string(test.outcome), func(t *testing.T) {
			t.Parallel()

			h := startLoop(t, nil, func(loopCall) PassResult {
				return PassResult{Outcome: test.outcome}
			})
			if call := h.nextCall(); call.trigger != TriggerStartup || call.attempt != 0 {
				t.Fatalf("стартовый проход = %s/%d, ожидалось startup/0", call.trigger, call.attempt)
			}
			if test.retryable {
				if delay := h.nextArm(); delay != retryDelayFirst {
					t.Fatalf("первый повтор через %s, ожидалось 15s", delay)
				}
			} else {
				h.expectNoArm()
			}
			if test.outcome == OutcomeCancelled {
				h.waitDone()
			}
		})
	}
}

func TestRunRetrySequenceAndBudget(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(loopCall) PassResult { return retryableResult() })

	if call := h.nextCall(); call.trigger != TriggerStartup || call.attempt != 0 {
		t.Fatalf("старт = %s/%d", call.trigger, call.attempt)
	}
	for attempt, wantDelay := range []time.Duration{
		retryDelayFirst, retryDelaySecond, retryDelayThird,
	} {
		if delay := h.nextArm(); delay != wantDelay {
			t.Fatalf("задержка перед попыткой %d = %s, ожидалось %s", attempt+1, delay, wantDelay)
		}
		h.timers.fireRetry()
		call := h.nextCall()
		if call.trigger != TriggerRetry || call.attempt != attempt+1 {
			t.Fatalf("попытка %d = %s/%d", attempt+1, call.trigger, call.attempt)
		}
	}

	// После третьей неудачи четвёртый таймер не взводится.
	h.expectNoArm()

	h.timers.fireTick()
	call := h.nextCall()
	if call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("после исчерпания тик дал %s/%d", call.trigger, call.attempt)
	}
	h.expectNoArm()
}

func TestRunTimerDoesNotConsumeBudget(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(loopCall) PassResult { return retryableResult() })

	h.nextCall()
	if delay := h.nextArm(); delay != retryDelayFirst {
		t.Fatalf("первый повтор через %s", delay)
	}

	// Тик снимает таймер до срабатывания: бюджет не расходуется, следующий
	// повтор снова начинается с 15 секунд.
	h.timers.fireTick()
	if call := h.nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("тик во время backoff дал %s/%d", call.trigger, call.attempt)
	}
	if delay := h.nextArm(); delay != retryDelayFirst {
		t.Fatalf("после снятого таймера повтор через %s, ожидалось 15s", delay)
	}

	h.timers.fireRetry()
	if call := h.nextCall(); call.attempt != 1 {
		t.Fatalf("начатая ускоренная попытка = %d, ожидалось 1", call.attempt)
	}
}

func TestRunTickKeepsConsumedBudget(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(loopCall) PassResult { return retryableResult() })

	h.nextCall()
	h.nextArm()
	h.timers.fireRetry()
	if call := h.nextCall(); call.attempt != 1 {
		t.Fatalf("ускоренная попытка = %d, ожидалось 1", call.attempt)
	}
	if delay := h.nextArm(); delay != retryDelaySecond {
		t.Fatalf("задержка перед попыткой 2 = %s", delay)
	}

	// Тик снимает таймер, но не пополняет бюджет: следующая попытка — 2.
	h.timers.fireTick()
	if call := h.nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("тик дал %s/%d", call.trigger, call.attempt)
	}
	if delay := h.nextArm(); delay != retryDelaySecond {
		t.Fatalf("после тика задержка %s, ожидалось 30s", delay)
	}
}

func TestRunSkipAndPartialKeepConsumedBudget(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(call loopCall) PassResult {
		switch call.index {
		case 2:
			return PassResult{Outcome: OutcomeSkippedPurgeLock}
		case 3:
			return PassResult{Outcome: OutcomePartial, Purged: 1}
		default:
			return retryableResult()
		}
	})

	h.nextCall()
	if delay := h.nextArm(); delay != retryDelayFirst {
		t.Fatalf("первый повтор через %s", delay)
	}

	h.timers.fireRetry()
	if call := h.nextCall(); call.attempt != 1 {
		t.Fatalf("первая попытка = %d", call.attempt)
	}
	if delay := h.nextArm(); delay != retryDelaySecond {
		t.Fatalf("после skip задержка %s, ожидалось 30s", delay)
	}

	h.timers.fireRetry()
	if call := h.nextCall(); call.attempt != 2 {
		t.Fatalf("вторая попытка = %d", call.attempt)
	}
	if delay := h.nextArm(); delay != retryDelayThird {
		t.Fatalf("после partial задержка %s, ожидалось 60s", delay)
	}
}

func TestRunWakeDuringBackoffIsAbsorbed(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(call loopCall) PassResult {
		if call.trigger == TriggerTick {
			return succeedResult()
		}
		return retryableResult()
	})

	h.nextCall()
	h.nextArm()

	h.service.signalPurgeNeeded()
	// Сигнал не должен дать проход: следующим событием обязан быть тик.
	h.expectNoCall()
	h.timers.fireTick()
	if call := h.nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("после Wake в backoff получен %s/%d, ожидался обычный тик", call.trigger, call.attempt)
	}
	h.expectNoCall()
}

func TestRunWakeStreamDoesNotAccelerateRetry(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(call loopCall) PassResult {
		if call.trigger == TriggerTick {
			return succeedResult()
		}
		return retryableResult()
	})

	h.nextCall()
	h.nextArm()
	for i := 0; i < 100; i++ {
		h.service.signalPurgeNeeded()
	}

	h.timers.fireTick()
	if call := h.nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("поток Wake дал %s/%d, ожидался один тик", call.trigger, call.attempt)
	}
	if delays := h.timers.delaySnapshot(); len(delays) != 1 {
		t.Fatalf("поток Wake изменил задержки: %v", delays)
	}
	h.expectNoCall()
}

func TestRunSimultaneousRetryTickWake(t *testing.T) {
	t.Parallel()

	var served atomic.Int32
	h := startLoop(t, nil, func(call loopCall) PassResult {
		if served.Add(1) == 1 {
			return retryableResult()
		}
		if call.trigger == TriggerTick {
			return succeedResult()
		}
		return retryableResult()
	})

	h.nextCall()
	h.nextArm()

	h.timers.fireRetry()
	h.timers.fireTick()
	h.service.signalPurgeNeeded()

	call := h.nextCall()
	if call.trigger != TriggerRetry || call.attempt != 1 {
		t.Fatalf("одновременные события дали %s/%d, приоритет у retry", call.trigger, call.attempt)
	}
	if delay := h.nextArm(); delay != retryDelaySecond {
		t.Fatalf("после retry 1 задержка %s, ожидалось 30s", delay)
	}

	// Тик, отправленный одновременно с retry, мог быть поглощён повтором или
	// прийти как следующий обычный проход. Допускается не более одного Tick:
	// второй обычный проход из того же события невозможен.
	select {
	case call := <-h.calls:
		if call.trigger != TriggerTick || call.attempt != 0 {
			t.Fatalf("после свёрнутых событий получен %s/%d", call.trigger, call.attempt)
		}
	case <-time.After(150 * time.Millisecond):
	}
	h.expectNoCall()
}

func TestRunCancellationHasPriority(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(loopCall) PassResult { return retryableResult() })
	h.nextCall()
	h.nextArm()

	h.cancel()
	h.timers.injectRetry()
	h.waitDone()

	if !h.timers.isStopped() {
		t.Fatal("после отмены таймер и тикер не остановлены")
	}
	if h.timers.isArmed() {
		t.Fatal("после отмены остался взведённый Retry-таймер")
	}
	select {
	case call := <-h.calls:
		t.Fatalf("после отмены выполнен проход %s/%d", call.trigger, call.attempt)
	default:
	}
}

func TestRunHasNoParallelPasses(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	h := startLoop(t, nil, func(call loopCall) PassResult {
		if call.index == 1 {
			<-release
			return retryableResult()
		}
		return succeedResult()
	})

	h.nextCall()
	h.service.signalPurgeNeeded()
	h.timers.fireTick()
	close(release)

	if call := h.nextCall(); call.trigger != TriggerTick || call.attempt != 0 {
		t.Fatalf("после блокирующего прохода получен %s/%d", call.trigger, call.attempt)
	}
	if got := h.maxConcurrent.Load(); got != 1 {
		t.Fatalf("одновременных проходов %d, ожидался 1", got)
	}
	h.expectNoCall()
}

func TestRunExhaustionEventOnce(t *testing.T) {
	t.Parallel()

	var logs logBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))

	h := startLoop(t, logger, func(loopCall) PassResult { return retryableResult() })
	h.nextCall()
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		h.nextArm()
		h.timers.fireRetry()
		h.nextCall()
	}
	h.expectNoArm()

	// Ещё два штатных прохода не должны повторять событие исчерпания.
	h.timers.fireTick()
	h.nextCall()
	h.timers.fireTick()
	h.nextCall()

	if got := strings.Count(logs.String(), retryExhaustedEvent); got != 1 {
		t.Fatalf("событий %s = %d, ожидалось 1: %s", retryExhaustedEvent, got, logs.String())
	}
	if !strings.Contains(logs.String(), `"attempts":3`) {
		t.Fatalf("событие не содержит attempts=3: %s", logs.String())
	}
	for _, forbidden := range []string{"space_id", `"error"`, "account_id", "object_key"} {
		if strings.Contains(logs.String(), forbidden) {
			t.Fatalf("событие содержит запрещённое поле %q: %s", forbidden, logs.String())
		}
	}
}

func TestRunPermanentFailureHasNoExhaustionEvent(t *testing.T) {
	t.Parallel()

	var logs logBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))

	h := startLoop(t, logger, func(call loopCall) PassResult {
		if call.trigger == TriggerStartup {
			return PassResult{Outcome: OutcomePermanentFailure}
		}
		return retryableResult()
	})

	h.nextCall()
	h.expectNoArm()

	h.timers.fireTick()
	if call := h.nextCall(); call.trigger != TriggerTick {
		t.Fatalf("после permanent_failure получен %s", call.trigger)
	}
	h.expectNoArm()

	if strings.Contains(logs.String(), retryExhaustedEvent) {
		t.Fatalf("permanent_failure не должен писать событие исчерпания: %s", logs.String())
	}
}

func TestRunCleanPassRestoresBudget(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(call loopCall) PassResult {
		switch {
		case call.index <= 4:
			return retryableResult()
		case call.index == 6:
			return succeedResult()
		default:
			return retryableResult()
		}
	})

	h.nextCall()
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		h.nextArm()
		h.timers.fireRetry()
		h.nextCall()
	}
	h.expectNoArm()

	// Тик в Exhausted: обычный проход, бюджет не пополняется.
	h.timers.fireTick()
	h.nextCall()
	h.expectNoArm()

	// Чистый проход сбрасывает бюджет.
	h.timers.fireTick()
	h.nextCall()
	h.expectNoArm()

	// Следующая неудача снова начинает серию с 15 секунд.
	h.timers.fireTick()
	h.nextCall()
	if delay := h.nextArm(); delay != retryDelayFirst {
		t.Fatalf("после восстановления задержка %s, ожидалось 15s", delay)
	}
}

func TestRunCleanupFailedDoesNotResetBudget(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(call loopCall) PassResult {
		switch call.index {
		case 1:
			return PassResult{Outcome: OutcomePartial, Purged: 1, CleanupFailed: true}
		case 2:
			return PassResult{Outcome: OutcomeSucceeded, CleanupFailed: true}
		default:
			return retryableResult()
		}
	})

	h.nextCall()
	if delay := h.nextArm(); delay != retryDelayFirst {
		t.Fatalf("cleanup-ошибка не взвела повтор: %s", delay)
	}

	// succeeded с CleanupFailed не является чистым проходом и не сбрасывает
	// бюджет: следующий повторяемый проход не должен начинать серию заново.
	h.timers.fireTick()
	h.nextCall()
	h.expectNoArm()

	h.timers.fireTick()
	h.nextCall()
	h.expectNoArm()
}

func TestRunWakeAfterExhaustionDoesNotRearm(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(loopCall) PassResult { return retryableResult() })

	h.nextCall()
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		h.nextArm()
		h.timers.fireRetry()
		h.nextCall()
	}
	h.expectNoArm()

	for i := 0; i < 2; i++ {
		h.service.signalPurgeNeeded()
		if call := h.nextCall(); call.trigger != TriggerWake || call.attempt != 0 {
			t.Fatalf("Wake в Exhausted дал %s/%d, ожидался обычный проход wake/0", call.trigger, call.attempt)
		}
		h.expectNoArm()
	}
}

func TestRunCancellationDuringPass(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	h := startLoop(t, nil, func(loopCall) PassResult {
		<-release
		return succeedResult()
	})

	h.nextCall()
	h.cancel()
	close(release)
	h.waitDone()

	if !h.timers.isStopped() {
		t.Fatal("после отмены во время прохода таймер и тикер не остановлены")
	}
	select {
	case call := <-h.calls:
		t.Fatalf("после отмены выполнен проход %s/%d", call.trigger, call.attempt)
	default:
	}
}

func TestRunStopsTimersOnExit(t *testing.T) {
	t.Parallel()

	h := startLoop(t, nil, func(loopCall) PassResult { return succeedResult() })
	h.nextCall()
	h.cancel()
	h.waitDone()

	if !h.timers.isStopped() {
		t.Fatal("Run не остановил тикер и таймер")
	}
	if h.concurrent.Load() != 0 {
		t.Fatalf("после завершения осталось %d проходов", h.concurrent.Load())
	}
}
