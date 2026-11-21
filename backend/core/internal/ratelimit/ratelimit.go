// Package ratelimit реализует ограничители попыток в памяти процесса.
//
// Ограничитель не хранит постоянных блокировок: окно скользит по времени, а
// после его окончания попытки снова разрешены. Состояние живёт только в
// процессе, поэтому перезапуск начинает окно заново, а несколько экземпляров
// сервиса считают попытки независимо. Для локального одноэкземплярного
// развёртывания этапа 2 это принятое ограничение.
package ratelimit

import (
	"sync"
	"time"
)

// defaultMaxKeys ограничивает память, которую может занять карта уникальных
// ключей. При переполнении освобождаются записи без активных проверок.
const defaultMaxKeys = 4096

// entry — окно попыток одного ключа. inflight учитывает проверки, которые уже
// выполняются: они резервируют место до результата, поэтому параллельные
// запросы не могут проскочить мимо предела.
type entry struct {
	attempts []time.Time
	inflight int
}

// Limiter — потокобезопасный ограничитель скользящего окна.
type Limiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	now     func() time.Time
	maxKeys int
	entries map[string]*entry
}

// New создаёт ограничитель с заданными пределом, окном и часами.
func New(limit int, window time.Duration, now func() time.Time) *Limiter {
	if limit < 1 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{
		limit:   limit,
		window:  window,
		now:     now,
		maxKeys: defaultMaxKeys,
		entries: make(map[string]*entry, 4),
	}
}

// Allow учитывает попытку целиком и сообщает, разрешена ли она. Метод
// подходит для операций, где каждая попытка считается независимо от исхода,
// например для мастера настройки. При отказе возвращает время до освобождения
// окна.
func (l *Limiter) Allow(key string) (time.Duration, bool) {
	if l == nil {
		return 0, true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	item := l.entry(key, now)
	item.attempts = prune(item.attempts, now, l.window)
	if len(item.attempts) >= l.limit {
		return retryAfter(item.attempts[0], now, l.window), false
	}
	item.attempts = append(item.attempts, now)
	return 0, true
}

// Begin резервирует место для проверки учётных данных. Вызывающий обязан
// завершить резерв одним из методов Fail, Succeed или Cancel. Резерв не даёт
// параллельным запросам обойти предел: учитываются и неудачи, и проверки в
// процессе выполнения.
func (l *Limiter) Begin(key string) (time.Duration, bool) {
	if l == nil {
		return 0, true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	item := l.entry(key, now)
	item.attempts = prune(item.attempts, now, l.window)
	if len(item.attempts)+item.inflight >= l.limit {
		if len(item.attempts) > 0 {
			return retryAfter(item.attempts[0], now, l.window), false
		}
		// Предел занят только параллельными проверками. Они завершатся
		// быстро, поэтому короткая задержка честнее полного окна.
		return time.Second, false
	}
	item.inflight++
	return 0, true
}

// Fail фиксирует неудачную попытку и освобождает резерв Begin.
func (l *Limiter) Fail(key string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	item := l.entry(key, now)
	if item.inflight > 0 {
		item.inflight--
	}
	item.attempts = append(prune(item.attempts, now, l.window), now)
	l.trim(now)
}

// Succeed освобождает резерв Begin и очищает окно ключа: после успешного
// входа прежние неудачи не должны ограничивать пользователя.
func (l *Limiter) Succeed(key string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	item, ok := l.entries[key]
	if !ok {
		return
	}
	if item.inflight > 0 {
		item.inflight--
	}
	item.attempts = nil
	if item.inflight == 0 {
		delete(l.entries, key)
	}
}

// Cancel освобождает резерв Begin без учёта попытки: так завершаются ошибки,
// не связанные с проверкой учётных данных, например недоступность базы.
func (l *Limiter) Cancel(key string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	item, ok := l.entries[key]
	if !ok {
		return
	}
	if item.inflight > 0 {
		item.inflight--
	}
	if item.inflight == 0 && len(item.attempts) == 0 {
		delete(l.entries, key)
	}
}

func (l *Limiter) entry(key string, now time.Time) *entry {
	item, ok := l.entries[key]
	if ok {
		return item
	}
	if len(l.entries) >= l.maxKeys {
		l.evict(now)
	}
	item = &entry{}
	l.entries[key] = item
	return item
}

// evict освобождает истёкшие записи, а при их отсутствии — самую старую
// запись без активных проверок. Это ограничивает память при большом числе
// уникальных логинов и не влияет на ключи, которые сейчас проверяются.
func (l *Limiter) evict(now time.Time) {
	for key, item := range l.entries {
		if item.inflight > 0 {
			continue
		}
		item.attempts = prune(item.attempts, now, l.window)
		if len(item.attempts) == 0 {
			delete(l.entries, key)
		}
	}
	if len(l.entries) < l.maxKeys {
		return
	}

	var (
		oldestKey  string
		oldestTime time.Time
	)
	for key, item := range l.entries {
		if item.inflight > 0 || len(item.attempts) == 0 {
			continue
		}
		last := item.attempts[len(item.attempts)-1]
		if oldestKey == "" || last.Before(oldestTime) {
			oldestKey = key
			oldestTime = last
		}
	}
	if oldestKey != "" {
		delete(l.entries, oldestKey)
	}
}

func (l *Limiter) trim(now time.Time) {
	for key, item := range l.entries {
		item.attempts = prune(item.attempts, now, l.window)
		if item.inflight == 0 && len(item.attempts) == 0 {
			delete(l.entries, key)
		}
	}
}

func prune(attempts []time.Time, now time.Time, window time.Duration) []time.Time {
	kept := attempts[:0]
	for _, attempt := range attempts {
		if now.Sub(attempt) < window {
			kept = append(kept, attempt)
			continue
		}
		if attempt.After(now) {
			// Часы могли сдвинуться назад; будущая попытка остаётся в окне.
			kept = append(kept, attempt)
		}
	}
	return kept
}

func retryAfter(first, now time.Time, window time.Duration) time.Duration {
	remaining := first.Add(window).Sub(now)
	if remaining <= 0 {
		return time.Second
	}
	return remaining
}
