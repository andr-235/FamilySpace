// Package auditretention удаляет события аудита старше принятого срока
// хранения: 90 суток (90 × 24 часа) от at, в UTC.
//
// Проход сравнивает at с порогом now − 90 суток, удаляет строки ограниченными
// батчами и идемпотентен: повтор не находит строк, а сбой PostgreSQL не
// оставляет частично удалённого батча. Несколько экземпляров Core API делят
// работу через FOR UPDATE SKIP LOCKED, поэтому строки не удаляются дважды.
//
// События, связанные с окончательно очищенным пространством, удаляются
// очисткой пространства независимо от возраста. Резервные копии вне охвата
// этого механизма.
package auditretention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// DefaultRetention — принятый срок хранения событий аудита.
	DefaultRetention = 90 * 24 * time.Hour
	// DefaultInterval — период фонового планировщика.
	DefaultInterval = time.Hour
	// DefaultPassTimeout ограничивает один проход: следующий тик продолжит
	// очистку.
	DefaultPassTimeout = 2 * time.Minute
	// DefaultBatchSize ограничивает число событий, удаляемых одним запросом.
	DefaultBatchSize = 500
)

// ErrUnavailable — очистка временно недоступна без раскрытия DSN и значений.
var ErrUnavailable = errors.New("очистка аудита временно недоступна")

// Options задаёт пределы прохода; нулевые значения заменяются принятыми.
type Options struct {
	Retention   time.Duration
	Interval    time.Duration
	PassTimeout time.Duration
	BatchSize   int
}

// DefaultOptions возвращает принятые пределы.
func DefaultOptions() Options {
	return Options{
		Retention:   DefaultRetention,
		Interval:    DefaultInterval,
		PassTimeout: DefaultPassTimeout,
		BatchSize:   DefaultBatchSize,
	}
}

// normalized заменяет незаданные пределы принятыми.
func (o Options) normalized() Options {
	defaults := DefaultOptions()
	if o.Retention <= 0 {
		o.Retention = defaults.Retention
	}
	if o.Interval <= 0 {
		o.Interval = defaults.Interval
	}
	if o.PassTimeout <= 0 {
		o.PassTimeout = defaults.PassTimeout
	}
	if o.BatchSize <= 0 {
		o.BatchSize = defaults.BatchSize
	}
	return o
}

// Service выполняет очистку аудита по сроку.
type Service struct {
	pool    *pgxpool.Pool
	now     func() time.Time
	options Options
}

// New создаёт сервис с принятыми пределами и системными часами.
func New(pool *pgxpool.Pool) *Service {
	return NewWithOptions(pool, time.Now, DefaultOptions())
}

// NewWithOptions создаёт сервис с внедряемыми часами и пределами.
func NewWithOptions(pool *pgxpool.Pool, now func() time.Time, options Options) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, now: now, options: options.normalized()}
}

// Run запускает очистку сразу при старте (продолжение после перезапуска) и
// далее с заданным интервалом до отмены контекста. После отмены новый проход не
// начинается.
func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	purge := func() {
		removed, err := s.ProcessDue(ctx, logger)
		if err != nil {
			logWarn(logger, "очистка аудита не завершена", err)
			return
		}
		if removed > 0 && logger != nil {
			logger.Info("события аудита очищены", "count", removed)
		}
	}

	runEvery(ctx, s.options.Interval, purge)
}

// runEvery выполняет проход сразу и далее по интервалу. Проверка перед
// проходом не даёт начать новую работу после отмены, даже если тик выбран
// одновременно с завершением контекста.
func runEvery(ctx context.Context, interval time.Duration, pass func()) {
	if ctx.Err() != nil {
		return
	}
	pass()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			pass()
		}
	}
}

// ProcessDue удаляет все события с at <= now − retention, доступные этому
// проходу. Возвращает число удалённых строк. Ошибка PostgreSQL возвращается
// после завершения уже удалённых батчей: удаление монотонно и повторяемо.
func (s *Service) ProcessDue(ctx context.Context, logger *slog.Logger) (int, error) {
	if s.pool == nil {
		return 0, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.PassTimeout)
	defer cancel()

	cutoff := s.now().UTC().Add(-s.options.Retention)
	removed := 0
	for {
		if ctx.Err() != nil {
			// Таймаут прохода не является ошибкой данных: следующий тик
			// продолжит с того, что осталось.
			return removed, nil
		}
		rows, err := s.deleteBatch(ctx, cutoff)
		if err != nil {
			return removed, err
		}
		removed += rows
		if rows < s.options.BatchSize {
			return removed, nil
		}
	}
}

// deleteBatch удаляет один батч. FOR UPDATE SKIP LOCKED разделяет работу между
// конкурентными проходами: уже заблокированные строки пропускаются, повторное
// удаление невозможно.
func (s *Service) deleteBatch(ctx context.Context, cutoff time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM audit_events
		WHERE id IN (
			SELECT id
			FROM audit_events
			WHERE at <= $1
			ORDER BY at
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)`,
		cutoff, s.options.BatchSize,
	)
	if err != nil {
		return 0, unavailable(err)
	}
	return int(tag.RowsAffected()), nil
}

func logWarn(logger *slog.Logger, message string, err error) {
	if logger == nil {
		return
	}
	logger.Warn(message, "error", err.Error())
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
