// Package pgadvisory управляет выделенным соединением PostgreSQL и
// упорядоченным набором session-level advisory-блокировок.
//
// Пакет не знает смысла ключей и не импортирует доменные пакеты. В текущем
// состоянии реализованы владение соединением, проверка дубликатов ключей,
// read-only проверка остаточных блокировок на выданном соединении и безопасное
// исключение соединения через Hijack + Close. Захват ключей, освобождение с
// проверкой pg_advisory_unlock и подключение к spacedeletion/accountpurge
// относятся к следующим задачам раздела 2 и здесь отсутствуют.
package pgadvisory

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// cleanupBudgetTimeout — утверждённый общий бюджет cleanup на проход.
	// Он покрывает закрытие соединения при повторном приобретении и не
	// создаётся заново для второй попытки.
	cleanupBudgetTimeout = 4 * time.Second
	// closeTimeout ограничивает одну попытку Close внутри общего бюджета.
	closeTimeout = 1 * time.Second
	// maxPrepareAttempts — максимум попыток получения соединения для проверки
	// остатка. Это локальная защита от небезопасного соединения, а не политика
	// повторов планировщика.
	maxPrepareAttempts = 2
)

// residualLocksSQL — утверждённая design §9.3.3 read-only проверка. Запрос
// выполняется на том же физическом соединении, которое потенциально будет
// удерживать блокировки, и никогда не снимает чужие приобретения.
const residualLocksSQL = `SELECT count(*)
FROM pg_locks
WHERE pid = pg_backend_pid()
  AND locktype = 'advisory'
  AND objsubid = 1
  AND database = (
    SELECT oid
    FROM pg_database
    WHERE datname = current_database()
  )
  AND ((classid::bigint << 32) | objid::bigint) = ANY($1::bigint[])`

// ErrNoKeys — пустой набор ключей отклоняется до обращения к пулу: Guard без
// ключей не выполняет свою функцию.
var ErrNoKeys = errors.New("pgadvisory: пустой набор ключей")

// ErrDuplicateKey — один и тот же ключ передан более одного раза. Дубликат
// отклоняется до SQL, чтобы не полагаться на reentrant-семантику PostgreSQL.
var ErrDuplicateKey = errors.New("pgadvisory: дубликат ключа")

// guardState — минимальная явная модель владения соединением. Терминальные
// состояния не обратимы.
type guardState uint8

const (
	stateOwned guardState = iota
	stateReleased
	stateExcluded
)

// closeReport фиксирует результат локального закрытия исключённого
// соединения. Ошибка Close сохраняется, но не приводит к повторному Close и
// не возвращает соединение в пул.
type closeReport struct {
	Err error
}

// prepareOutcome — результат подготовки выделенного соединения. Acquired в
// этой задаче не вводится: ключи ещё не захвачены.
type prepareOutcome uint8

const (
	// prepareFailed — соединение не получено или проверка не доказала чистоту.
	// Соединение отсутствует либо уже исключено.
	prepareFailed prepareOutcome = iota
	// prepareReady — проверка остатка успешна, соединение чистое и передано
	// внутренней фазе Guard. Это не означает захват ключей.
	prepareReady
	// prepareStatusUnknown — совпадающий остаток обнаружен на обеих попытках.
	// Ни одно соединение не возвращено в пул, захват ключей не выполняется.
	prepareStatusUnknown
)

// prepareResult — внутренний результат задач 2.1–2.2. Полный контракт Guard
// с Acquired/Busy появится вместе с захватом ключей.
type prepareResult struct {
	outcome      prepareOutcome
	guard        *guard
	attempts     int
	closeReports []closeReport
	err          error
}

// guard — единственный владелец выделенного соединения от получения из пула
// до терминального состояния. Вызывающая сторона не получает *pgxpool.Conn и
// не может вернуть его в пул или изъять напрямую.
type guard struct {
	conn   dedicatedConn
	keys   []int64
	state  guardState
	budget cleanupBudget
	now    func() time.Time
}

// release возвращает чистое соединение в пул. В задачах 2.1–2.2 Guard ещё не
// удерживает ключи, поэтому SQL не выполняется. Освобождение захваченных
// ключей с проверкой boolean появится в задаче 2.4; этот метод не является
// полным Guard.Release.
func (g *guard) release() {
	if g == nil || g.state != stateOwned {
		return
	}
	g.state = stateReleased
	g.conn.release()
}

// exclude изымает соединение из пула и закрывает его на отдельном
// ограниченном cleanup-контексте. Повторный вызов после release/exclude —
// no-op: Hijack и Close выполняются не более одного раза.
func (g *guard) exclude() closeReport {
	if g == nil || g.state != stateOwned {
		return closeReport{}
	}
	raw := g.conn.hijack()
	g.state = stateExcluded

	ctx, cancel := g.budget.closeContext(g.now)
	defer cancel()
	return closeReport{Err: raw.Close(ctx)}
}

// cleanupBudget — единый дедлайн cleanup на проход. Повторное приобретение
// соединения не создаёт новый бюджет: закрытие небезопасного соединения
// расходует тот же резерв.
type cleanupBudget struct {
	deadline time.Time
}

func newCleanupBudget(now func() time.Time) cleanupBudget {
	return cleanupBudget{deadline: now().Add(cleanupBudgetTimeout)}
}

// closeContext создаёт независимый от родительского контекста контекст
// закрытия. Дедлайн не превышает ни closeTimeout, ни общий бюджет.
func (b cleanupBudget) closeContext(now func() time.Time) (context.Context, context.CancelFunc) {
	deadline := now().Add(closeTimeout)
	if b.deadline.Before(deadline) {
		deadline = b.deadline
	}
	return context.WithDeadline(context.Background(), deadline)
}

// dedicatedConn — минимальная граница выделенного соединения. Она позволяет
// проверить владение и инъекцию ошибок, не отдавая доменным сервисам
// физическое соединение.
type dedicatedConn interface {
	queryRow(ctx context.Context, sql string, args ...any) pgx.Row
	release()
	hijack() closeableConn
}

// closeableConn — соединение, изъятое из пула. Production-реализация —
// *pgx.Conn.
type closeableConn interface {
	Close(ctx context.Context) error
}

// connector — источник выделенных соединений. Production-реализация —
// poolConnector поверх *pgxpool.Pool.
type connector interface {
	acquire(ctx context.Context) (dedicatedConn, error)
}

type poolConnector struct {
	pool *pgxpool.Pool
}

func (c poolConnector) acquire(ctx context.Context) (dedicatedConn, error) {
	conn, err := c.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return &poolConn{Conn: conn}, nil
}

type poolConn struct {
	Conn *pgxpool.Conn
}

func (c *poolConn) queryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return c.Conn.QueryRow(ctx, sql, args...)
}

func (c *poolConn) release() {
	c.Conn.Release()
}

func (c *poolConn) hijack() closeableConn {
	return c.Conn.Hijack()
}

// prepare получает соединение, проверяет остаточные блокировки на нём и при
// необходимости исключает небезопасное соединение с одной повторной попыткой.
// Функция намеренно не экспортируется: полноценный Acquire с реальным
// захватом ключей относится к задаче 2.3.
func prepare(ctx context.Context, pool *pgxpool.Pool, keys []int64) prepareResult {
	return prepareWith(ctx, poolConnector{pool: pool}, keys, time.Now)
}

func prepareWith(ctx context.Context, source connector, keys []int64, now func() time.Time) prepareResult {
	if err := validateKeys(keys); err != nil {
		return prepareResult{outcome: prepareFailed, err: err}
	}

	budget := newCleanupBudget(now)
	result := prepareResult{outcome: prepareFailed}

	for result.attempts < maxPrepareAttempts {
		// После подтверждённого завершения родителя новые Acquire не
		// начинаются. Уже полученное небезопасное соединение к этому моменту
		// уже исключено на независимом cleanup-контексте.
		if err := ctx.Err(); err != nil {
			result.err = err
			return result
		}

		conn, err := source.acquire(ctx)
		result.attempts++
		if err != nil {
			result.err = err
			return result
		}

		residual, checkErr := checkResidualLocks(ctx, conn, keys)
		if checkErr != nil {
			// Любая ошибка проверки означает отсутствие доказательства
			// чистоты. Соединение не возвращается в пул.
			result.closeReports = append(result.closeReports, excludeConn(conn, budget, now))
			result.err = checkErr
			return result
		}

		if residual == 0 {
			result.outcome = prepareReady
			result.guard = &guard{
				conn:   conn,
				keys:   append([]int64(nil), keys...),
				state:  stateOwned,
				budget: budget,
				now:    now,
			}
			return result
		}

		// Остаток делает соединение небезопасным: Hijack + Close, без
		// pg_advisory_unlock и без возврата в пул.
		result.closeReports = append(result.closeReports, excludeConn(conn, budget, now))
	}

	// Остаток найден на обеих попытках: захват ключей не выполняется, третья
	// попытка запрещена.
	result.outcome = prepareStatusUnknown
	return result
}

func checkResidualLocks(ctx context.Context, conn dedicatedConn, keys []int64) (int64, error) {
	var count int64
	if err := conn.queryRow(ctx, residualLocksSQL, keys).Scan(&count); err != nil {
		return 0, err
	}
	if count < 0 {
		return 0, errors.New("pgadvisory: отрицательное число остаточных блокировок")
	}
	return count, nil
}

func excludeConn(conn dedicatedConn, budget cleanupBudget, now func() time.Time) closeReport {
	raw := conn.hijack()
	ctx, cancel := budget.closeContext(now)
	defer cancel()
	return closeReport{Err: raw.Close(ctx)}
}

func validateKeys(keys []int64) error {
	if len(keys) == 0 {
		return ErrNoKeys
	}
	seen := make(map[int64]struct{}, len(keys))
	for _, key := range keys {
		if _, ok := seen[key]; ok {
			return fmt.Errorf("%w: %d", ErrDuplicateKey, key)
		}
		seen[key] = struct{}{}
	}
	return nil
}
