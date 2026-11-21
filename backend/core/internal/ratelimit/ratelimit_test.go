package ratelimit

import (
	"sync"
	"testing"
	"time"
)

func TestAllowWindowAndRetryAfter(t *testing.T) {
	t.Parallel()

	current := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	limiter := New(3, 15*time.Minute, func() time.Time { return current })

	for attempt := 1; attempt <= 3; attempt++ {
		if _, allowed := limiter.Allow("key"); !allowed {
			t.Fatalf("попытка %d отклонена внутри лимита", attempt)
		}
	}

	retryAfter, allowed := limiter.Allow("key")
	if allowed {
		t.Fatal("попытка сверх лимита разрешена")
	}
	if retryAfter != 15*time.Minute {
		t.Fatalf("Retry-After = %s, ожидалось 15m", retryAfter)
	}

	if _, allowed := limiter.Allow("other"); !allowed {
		t.Fatal("лимит одного ключа затронул другой")
	}

	current = current.Add(15*time.Minute + time.Second)
	if _, allowed := limiter.Allow("key"); !allowed {
		t.Fatal("попытка не разрешена после окна")
	}
}

func TestBeginFailAndSucceed(t *testing.T) {
	t.Parallel()

	current := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	limiter := New(2, 15*time.Minute, func() time.Time { return current })

	if _, allowed := limiter.Begin("key"); !allowed {
		t.Fatal("первый резерв отклонён")
	}
	if _, allowed := limiter.Begin("key"); !allowed {
		t.Fatal("второй резерв отклонён")
	}
	if _, allowed := limiter.Begin("key"); allowed {
		t.Fatal("третий резерв разрешён при двух активных проверках")
	}

	limiter.Fail("key")
	if _, allowed := limiter.Begin("key"); allowed {
		t.Fatal("резерв разрешён после одной неудачи и одного активного резерва")
	}
	limiter.Fail("key")
	if _, allowed := limiter.Begin("key"); allowed {
		t.Fatal("резерв разрешён после двух неудач")
	}

	limiter.Succeed("key")
	if retryAfter, allowed := limiter.Begin("key"); !allowed {
		t.Fatalf("успех не очистил окно: %s", retryAfter)
	}
	limiter.Cancel("key")
}

func TestConcurrentBeginAdmitsAtMostLimit(t *testing.T) {
	t.Parallel()

	const (
		limit    = 10
		requests = 40
	)
	limiter := New(limit, 15*time.Minute, time.Now)

	results := make(chan bool, requests)
	release := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(requests)
	for i := 0; i < requests; i++ {
		go func() {
			defer workers.Done()
			_, allowed := limiter.Begin("key")
			results <- allowed
			if allowed {
				<-release
				limiter.Cancel("key")
			}
		}()
	}

	admitted := 0
	for i := 0; i < requests; i++ {
		if <-results {
			admitted++
		}
	}
	if admitted != limit {
		t.Fatalf("одновременно допущено %d проверок, ожидалось %d", admitted, limit)
	}
	close(release)
	workers.Wait()

	if _, allowed := limiter.Begin("key"); !allowed {
		t.Fatal("после отмены резервов лимит не восстановлен")
	}
}

func TestConcurrentAllowCountsEveryAttempt(t *testing.T) {
	t.Parallel()

	const (
		limit    = 5
		requests = 30
	)
	limiter := New(limit, 15*time.Minute, time.Now)

	var (
		workers sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)
	workers.Add(requests)
	for i := 0; i < requests; i++ {
		go func() {
			defer workers.Done()
			if _, granted := limiter.Allow("key"); granted {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	workers.Wait()

	if allowed != limit {
		t.Fatalf("разрешено %d попыток, ожидалось %d", allowed, limit)
	}
}

func TestNilLimiterAllows(t *testing.T) {
	t.Parallel()

	var limiter *Limiter
	if _, allowed := limiter.Allow("key"); !allowed {
		t.Fatal("nil-ограничитель отклонил Allow")
	}
	if _, allowed := limiter.Begin("key"); !allowed {
		t.Fatal("nil-ограничитель отклонил Begin")
	}
	limiter.Fail("key")
	limiter.Succeed("key")
	limiter.Cancel("key")
}
