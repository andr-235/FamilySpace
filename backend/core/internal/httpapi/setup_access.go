package httpapi

import (
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// SetupAttemptLimit и SetupAttemptWindow ограничивают попытки настройки
	// без постоянной блокировки (design).
	SetupAttemptLimit  = 5
	SetupAttemptWindow = 15 * time.Minute
)

// productionSetupOrigins — опубликованные локальные точки входа. IPv6
// намеренно отсутствует: порт gateway опубликован только на 127.0.0.1.
var productionSetupOrigins = []string{
	"http://127.0.0.1:8080",
	"http://localhost:8080",
}

// SetupAccess — точный allowlist Host и Origin для маршрутов настройки.
// Production-точки входа фиксированы; dev-профиль добавляется только явной
// конфигурацией и не расширяет основной список автоматически.
type SetupAccess struct {
	hosts   map[string]struct{}
	origins map[string]struct{}
}

// NewSetupAccess собирает allowlist из production-точек входа и явно
// перечисленных dev-origin. Некорректные значения dev-конфигурации уже
// отклонены config.Load, поэтому здесь они пропускаются.
func NewSetupAccess(devOrigins []string) SetupAccess {
	access := SetupAccess{
		hosts:   make(map[string]struct{}, len(productionSetupOrigins)+len(devOrigins)),
		origins: make(map[string]struct{}, len(productionSetupOrigins)+len(devOrigins)),
	}
	origins := append(append([]string{}, productionSetupOrigins...), devOrigins...)
	for _, origin := range origins {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			continue
		}
		access.hosts[strings.ToLower(parsed.Host)] = struct{}{}
		access.origins[strings.ToLower(parsed.Scheme+"://"+parsed.Host)] = struct{}{}
	}
	return access
}

// AllowsHost проверяет точное совпадение Host, включая порт. Суффиксы,
// поддомены и произвольные порты не принимаются.
func (a SetupAccess) AllowsHost(host string) bool {
	_, ok := a.hosts[strings.ToLower(strings.TrimSpace(host))]
	return ok
}

// AllowsOrigin проверяет, что Origin указывает на разрешённую локальную точку
// входа: схема и host:port совпадают, путь отсутствует, userinfo и параметры
// не допускаются. Значение "null" отклоняется.
func (a SetupAccess) AllowsOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return false
	}
	_, ok := a.origins[strings.ToLower(parsed.Scheme+"://"+parsed.Host)]
	return ok
}

// SetupLimiter — ограничитель попыток настройки в памяти процесса.
//
// Область действия — прямой адрес соединения (адрес gateway в сети Compose),
// а не X-Forwarded-For и подобные заголовки. После перезапуска Core API окно
// начинается заново; состояние настройки при этом остаётся в PostgreSQL.
type SetupLimiter struct {
	mu       sync.Mutex
	limit    int
	window   time.Duration
	now      func() time.Time
	attempts map[string][]time.Time
}

// NewSetupLimiter создаёт ограничитель с заданными пределом, окном и часами.
func NewSetupLimiter(limit int, window time.Duration, now func() time.Time) *SetupLimiter {
	if limit < 1 {
		limit = 1
	}
	if now == nil {
		now = time.Now
	}
	return &SetupLimiter{
		limit:    limit,
		window:   window,
		now:      now,
		attempts: make(map[string][]time.Time, 4),
	}
}

// Allow учитывает попытку и сообщает, разрешена ли она. При отказе возвращает
// время до освобождения окна.
func (l *SetupLimiter) Allow(key string) (time.Duration, bool) {
	if l == nil {
		return 0, true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	recent := l.attempts[key][:0]
	for _, attempt := range l.attempts[key] {
		if now.Sub(attempt) < l.window {
			recent = append(recent, attempt)
		}
	}
	if len(recent) >= l.limit {
		l.attempts[key] = recent
		return recent[0].Add(l.window).Sub(now), false
	}
	l.attempts[key] = append(recent, now)
	return 0, true
}
