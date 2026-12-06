package spacedeletion

import (
	"sync"
	"testing"
	"time"
)

// wakeWatchdog ограничивает только ожидание теста при дефекте: успешный
// сценарий синхронизируется каналами и WaitGroup без ожидания по времени.
const wakeWatchdog = 10 * time.Second

// newWakeTestService создаёт сервис через публичный конструктор, чтобы тесты
// проверяли тот же канал wake, который получают production-вызовы.
func newWakeTestService(t *testing.T) *Service {
	t.Helper()
	return NewWithOptions(nil, nil, nil, DefaultOptions())
}

// mustComplete выполняет fn и сообщает об ошибке, если fn не завершилась.
// Таймаут служит защитой от зависания, а не способом синхронизации.
func mustComplete(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(wakeWatchdog):
		t.Fatal("signalPurgeNeeded заблокировался без получателя")
	}
}

// receiveWakeToken извлекает ожидающий токен и падает, если его нет.
func receiveWakeToken(t *testing.T, service *Service) {
	t.Helper()
	select {
	case <-service.wake:
	default:
		t.Fatal("в канале wake нет ожидающего токена")
	}
}

func TestWakeChannelInitializedWithCapacityOne(t *testing.T) {
	t.Parallel()

	service := newWakeTestService(t)

	if service.wake == nil {
		t.Fatal("NewWithOptions не создал канал wake")
	}
	if got := cap(service.wake); got != 1 {
		t.Fatalf("ёмкость wake = %d, ожидалась 1", got)
	}
	if got := len(service.wake); got != 0 {
		t.Fatalf("новый канал wake содержит %d токенов, ожидалось 0", got)
	}
}

func TestFirstSignalLeavesOneToken(t *testing.T) {
	t.Parallel()

	service := newWakeTestService(t)

	service.signalPurgeNeeded()
	if got := len(service.wake); got != 1 {
		t.Fatalf("после первого сигнала в канале %d токенов, ожидался 1", got)
	}

	receiveWakeToken(t, service)
	if got := len(service.wake); got != 0 {
		t.Fatalf("после извлечения в канале %d токенов, ожидалось 0", got)
	}
}

func TestHundredSignalsWithoutReceiverDoNotBlock(t *testing.T) {
	t.Parallel()

	service := newWakeTestService(t)

	mustComplete(t, func() {
		for i := 0; i < 100; i++ {
			service.signalPurgeNeeded()
		}
	})

	if got := len(service.wake); got != 1 {
		t.Fatalf("после 100 сигналов в канале %d токенов, ожидался 1", got)
	}
	receiveWakeToken(t, service)
	if got := len(service.wake); got != 0 {
		t.Fatalf("после извлечения в канале %d токенов, ожидалось 0", got)
	}
}

func TestConcurrentSignalsCoalesceToOneToken(t *testing.T) {
	t.Parallel()

	service := newWakeTestService(t)

	const senders = 100
	var (
		start     = make(chan struct{})
		ready     sync.WaitGroup
		sendersWG sync.WaitGroup
	)
	ready.Add(senders)
	sendersWG.Add(senders)
	for i := 0; i < senders; i++ {
		go func() {
			defer sendersWG.Done()
			ready.Done()
			<-start // барьер: все отправители сигналят одновременно
			service.signalPurgeNeeded()
		}()
	}
	ready.Wait()
	close(start)
	sendersWG.Wait()

	if got := len(service.wake); got != 1 {
		t.Fatalf("после конкурентных сигналов в канале %d токенов, ожидался 1", got)
	}
	receiveWakeToken(t, service)
	if got := len(service.wake); got != 0 {
		t.Fatalf("после извлечения в канале %d токенов, ожидалось 0", got)
	}
}

func TestSignalAfterDrainSucceeds(t *testing.T) {
	t.Parallel()

	service := newWakeTestService(t)

	service.signalPurgeNeeded()
	receiveWakeToken(t, service)

	service.signalPurgeNeeded()
	if got := len(service.wake); got != 1 {
		t.Fatalf("после повторного сигнала в канале %d токенов, ожидался 1", got)
	}
	receiveWakeToken(t, service)
}

func TestServiceInstancesHaveIndependentWakeChannels(t *testing.T) {
	t.Parallel()

	first := newWakeTestService(t)
	second := newWakeTestService(t)

	first.signalPurgeNeeded()
	if got := len(second.wake); got != 0 {
		t.Fatalf("сигнал первого экземпляра попал во второй: %d токенов", got)
	}

	second.signalPurgeNeeded()
	if got := len(first.wake); got != 1 {
		t.Fatalf("канал первого экземпляра содержит %d токенов, ожидался 1", got)
	}
	if got := len(second.wake); got != 1 {
		t.Fatalf("канал второго экземпляра содержит %d токенов, ожидался 1", got)
	}

	receiveWakeToken(t, first)
	receiveWakeToken(t, second)
}

func TestSignalWithoutReceiverDoesNotBlockSender(t *testing.T) {
	t.Parallel()

	service := newWakeTestService(t)

	mustComplete(t, func() {
		// Никто не читает канал: первый сигнал заполняет его, второй должен
		// быть отброшен без блокировки.
		service.signalPurgeNeeded()
		service.signalPurgeNeeded()
	})

	if got := len(service.wake); got != 1 {
		t.Fatalf("без получателя в канале %d токенов, ожидался 1", got)
	}
}
