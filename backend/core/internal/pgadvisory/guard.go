// Package pgadvisory управляет выделенным соединением PostgreSQL и
// упорядоченным набором session-level advisory-блокировок. Пакет не знает
// смысла ключей и не импортирует доменные пакеты. Guard единолично владеет
// соединением от получения из пула до терминального состояния, захватывает
// переданные ключи в заданном порядке, освобождает их в обратном порядке и
// проверяет ошибку и boolean каждого pg_advisory_unlock. Guard подключён
// только к spacedeletion (задача 2.6 не принята); accountpurge и событийный
// планировщик относятся к следующим задачам.
package pgadvisory

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// cleanupBudgetTimeout — утверждённый общий бюджет cleanup на проход.
	// Он создаётся один раз при Acquire как оставшаяся длительность, не
	// уменьшается во время владения и не пополняется при освобождении.
	cleanupBudgetTimeout = 4 * time.Second
	// unlockTimeout ограничивает одну операцию unlock внутри общего бюджета.
	unlockTimeout = 1 * time.Second
	// closeTimeout ограничивает одну попытку Close внутри общего бюджета.
	closeTimeout = 1 * time.Second
	// maxPrepareAttempts — максимум попыток получения соединения для проверки
	// остатка. Это локальная защита от небезопасного соединения, а не политика
	// повторов планировщика.
	maxPrepareAttempts = 2
)

const (
	// residualLocksSQL — утверждённая design §9.3.3 read-only проверка. Запрос
	// выполняется на том же физическом соединении, которое потенциально будет
	// удерживать блокировки, и никогда не снимает чужие приобретения.
	residualLocksSQL = `SELECT count(*)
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

	// acquireLockSQL — session-level неблокирующий захват. Результат обязательно
	// читается через Scan в boolean.
	acquireLockSQL = `SELECT pg_try_advisory_lock($1)`
	// unlockLockSQL — session-level освобождение с обязательной проверкой
	// ошибки и boolean.
	unlockLockSQL = `SELECT pg_advisory_unlock($1)`
)

var (
	// ErrNoKeys — пустой набор ключей отклоняется до обращения к пулу.
	ErrNoKeys = errors.New("pgadvisory: пустой набор ключей")
	// ErrDuplicateKey — один и тот же ключ передан более одного раза.
	ErrDuplicateKey = errors.New("pgadvisory: дубликат ключа")
	// ErrNoPool — Acquire вызван без пула.
	ErrNoPool = errors.New("pgadvisory: пул не задан")
	// ErrResidualLocks — после двух подготовленных соединений остаток
	// advisory-блокировок доказан, захват не выполняется.
	ErrResidualLocks = errors.New("pgadvisory: остаточные advisory-блокировки")
	// ErrGuardNotInitialized — Guard не владеет соединением. Нулевое значение,
	// nil-указатель и внутренне некорректный Guard не дают ложного успеха.
	ErrGuardNotInitialized = errors.New("pgadvisory: Guard не инициализирован")
	// ErrUnlockFalse — pg_advisory_unlock вернул false для учтённого ключа.
	ErrUnlockFalse = errors.New("pgadvisory: pg_advisory_unlock вернул false")
	// ErrUnlockFailed — pg_advisory_unlock завершился ошибкой или ошибкой Scan.
	ErrUnlockFailed = errors.New("pgadvisory: pg_advisory_unlock завершился ошибкой")
	// ErrCloseFailed — локальное закрытие исключённого соединения не
	// подтверждено. Это не заменяет доказательство завершения серверной сессии.
	ErrCloseFailed = errors.New("pgadvisory: закрытие исключённого соединения не подтверждено")
	// ErrCleanupBudgetExhausted — общий cleanup-дедлайн исчерпан до отправки
	// следующей SQL-команды. Новые unlock не выполняются, соединение
	// исключается, локальный транспорт закрывается по контракту pgx.
	ErrCleanupBudgetExhausted = errors.New("pgadvisory: cleanup-бюджет исчерпан")
)

// Reason — безопасная структурированная причина для будущего доменного
// адаптера. Пакет не знает, какой ключ является purge или reconcile.
type Reason string

const (
	ReasonPostgresUnavailable            Reason = "postgres_unavailable"
	ReasonAdvisoryAcquireUnknown         Reason = "advisory_acquire_unknown"
	ReasonAdvisoryUnlockFalse            Reason = "advisory_unlock_false"
	ReasonAdvisoryUnlockFailed           Reason = "advisory_unlock_failed"
	ReasonAdvisoryConnectionCloseFailed  Reason = "advisory_connection_close_failed"
	ReasonAdvisoryCleanupBudgetExhausted Reason = "advisory_cleanup_budget_exhausted"
)

// guardState — явная модель владения. Нулевое значение — Uninitialized;
// Released и Excluded терминальны и не обратимы.
type guardState uint8

const (
	stateUninitialized guardState = iota
	stateOwned
	stateReleased
	stateExcluded
)

// CloseReport фиксирует результат локального закрытия исключённого
// соединения. Ошибка Close сохраняется, но не приводит к повторному Close и
// не возвращает соединение в пул. Reason содержит безопасную категорию
// advisory_connection_close_failed при ошибке Close; при успешном закрытии он
// пуст. Отчёт доступен на всех путях исключения независимо от основной
// причины прохода, поэтому категория не теряется при одновременной ошибке
// unlock.
type CloseReport struct {
	Err    error
	Reason Reason
}

// ReleaseReport — результат освобождения учтённых ключей. OK означает, что
// все ключи подтверждённо освобождены и соединение возвращено в пул.
// UnlockError и CloseError сохраняются раздельно; HasFailedKey отличает
// отсутствие проблемного ключа от валидного ключа 0. BudgetExhausted означает,
// что общий cleanup-дедлайн истёк до отправки следующей SQL-команды. Reason —
// основная причина неуспеха; CloseReason — отдельная безопасная категория
// отказа Close, чтобы одновременная ошибка unlock и Close сохраняла обе
// причины без выбора глобального приоритета.
type ReleaseReport struct {
	OK              bool
	FailedKey       int64
	HasFailedKey    bool
	UnlockFalse     bool
	UnlockError     error
	CloseError      error
	Excluded        bool
	BudgetExhausted bool
	Reason          Reason
	CloseReason     Reason
}

// Err возвращает типизированную причину неуспеха, сохраняя все причины
// (unlock, исчерпание бюджета и Close) без взаимного перезаписывания.
func (r ReleaseReport) Err() error {
	if r.OK {
		return nil
	}
	var causes []error
	switch {
	case r.UnlockFalse:
		causes = append(causes, fmt.Errorf("%w: key %d", ErrUnlockFalse, r.FailedKey))
	case r.UnlockError != nil:
		causes = append(causes, fmt.Errorf("%w: %w", ErrUnlockFailed, r.UnlockError))
	}
	if r.BudgetExhausted {
		causes = append(causes, ErrCleanupBudgetExhausted)
	}
	if r.CloseError != nil {
		causes = append(causes, fmt.Errorf("%w: %w", ErrCloseFailed, r.CloseError))
	}
	if len(causes) == 0 {
		return ErrGuardNotInitialized
	}
	return errors.Join(causes...)
}

// AcquireOutcome — результат захвата набора ключей. Busy означает
// доказанную занятость конкретного ключа без ошибки; Unknown означает, что
// результат команды захвата не доказан.
type AcquireOutcome uint8

const (
	// AcquireFailed — соединение не получено, набор отклонён, подготовка не
	// доказала чистоту либо освобождение после Busy не подтверждено.
	AcquireFailed AcquireOutcome = iota
	// AcquireBusy — ключ занят, ранее захваченные ключи подтверждённо
	// освобождены, соединение возвращено в пул.
	AcquireBusy
	// AcquireUnknown — результат захвата неизвестен либо остаток обнаружен
	// на обеих попытках. Guard не создан, небезопасное соединение исключено.
	AcquireUnknown
	// AcquireAcquired — все ключи подтверждённо захвачены.
	AcquireAcquired
)

// AcquireResult — структурированный результат Acquire. Key/HasKey указывают
// занятый или проблемный ключ; Busy сохраняется даже при неуспешном cleanup
// после занятости. Release не nil, если ранее захваченные ключи освобождались
// при частичном захвате.
type AcquireResult struct {
	Outcome         AcquireOutcome
	Guard           *Guard
	Key             int64
	HasKey          bool
	Busy            bool
	BudgetExhausted bool
	Attempts        int
	CloseReports    []CloseReport
	Release         *ReleaseReport
	Err             error
	Reason          Reason
}

// Guard — единственный владелец выделенного соединения. Копирование Guard
// не создаёт второго владения: копии указывают на одно внутреннее состояние.
// Guard не предназначен для конкурентного использования, кроме идемпотентного
// Release, который защищён внутренним мьютексом.
type Guard struct {
	inner *guard
}

// Release освобождает учтённые ключи в обратном порядке и возвращает
// соединение в пул только после подтверждения каждого unlock. Повторный
// Release и Release после исключения — no-op с сохранением первоначального
// терминального отчёта.
func (g *Guard) Release() ReleaseReport {
	if g == nil || g.inner == nil {
		return ReleaseReport{UnlockError: ErrGuardNotInitialized}
	}
	return g.inner.release()
}

type guard struct {
	mu       sync.Mutex
	conn     dedicatedConn
	keys     []int64
	acquired []int64
	state    guardState
	budget   cleanupBudget
	now      func() time.Time
	report   ReleaseReport
}

// Acquire получает упорядоченный набор ключей. Пакет не сортирует ключи и не
// знает их доменного смысла.
func Acquire(ctx context.Context, pool *pgxpool.Pool, keys ...int64) AcquireResult {
	if pool == nil {
		return AcquireResult{Outcome: AcquireFailed, Err: ErrNoPool}
	}
	return acquireWith(ctx, poolConnector{pool: pool}, keys, time.Now)
}

func acquireWith(ctx context.Context, source connector, keys []int64, now func() time.Time) AcquireResult {
	if err := validateKeys(keys); err != nil {
		return AcquireResult{Outcome: AcquireFailed, Err: err}
	}

	budget := newCleanupBudget()
	result := AcquireResult{Outcome: AcquireFailed}

	for result.Attempts < maxPrepareAttempts {
		// После завершения родителя новые Acquire не начинаются.
		if err := ctx.Err(); err != nil {
			result.Err = err
			return result
		}

		conn, err := source.acquire(ctx)
		result.Attempts++
		if err != nil {
			result.Err = err
			result.Reason = ReasonPostgresUnavailable
			return result
		}

		residual, checkErr := checkResidualLocks(ctx, conn, keys)
		if checkErr != nil {
			// Любая ошибка проверки означает отсутствие доказательства
			// чистоты. Соединение не возвращается в пул. Повторной попытки
			// нет: ошибка проверки не доказывает, что новое соединение чище.
			result.CloseReports = append(result.CloseReports, excludeConn(conn, &budget, now))
			result.BudgetExhausted = budget.remaining <= 0
			result.Err = checkErr
			// Ошибка проверки остатков относится к утверждённой безопасной
			// категории advisory_acquire_unknown. Структурный признак
			// отличает её от отмены родителя до проверки, когда Reason
			// остаётся пустым, и не зависит от состояния контекста.
			result.Reason = ReasonAdvisoryAcquireUnknown
			return result
		}

		if residual == 0 {
			return captureAcquired(ctx, conn, keys, &budget, now, result)
		}

		// Остаток делает соединение небезопасным: Hijack + Close, без
		// pg_advisory_unlock и без возврата в пул. Следующая попытка
		// разрешена только при живом родительском контексте.
		result.CloseReports = append(result.CloseReports, excludeConn(conn, &budget, now))
	}

	// Остаток найден на обеих попытках: захват ключей не выполняется, третья
	// попытка запрещена.
	result.Outcome = AcquireUnknown
	result.Err = ErrResidualLocks
	return result
}

func captureAcquired(
	ctx context.Context,
	conn dedicatedConn,
	keys []int64,
	budget *cleanupBudget,
	now func() time.Time,
	result AcquireResult,
) AcquireResult {
	acquired := make([]int64, 0, len(keys))

	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			if len(acquired) == 0 {
				// Ни одна команда захвата ещё не отправлена: чистое
				// соединение безопасно вернуть в пул.
				conn.release()
				result.Err = err
				return result
			}
			// Отмена между захватами: текущий ключ не считаем свободным.
			result.Outcome = AcquireUnknown
			result.Key = key
			result.HasKey = true
			result.Err = err
			result.CloseReports = append(result.CloseReports, excludeConn(conn, budget, now))
			return result
		}

		var locked bool
		if err := conn.queryRow(ctx, acquireLockSQL, key).Scan(&locked); err != nil {
			// Ошибка команды не доказывает, что сервер её не выполнил.
			// Ранее захваченные ключи отдельно не разблокируются.
			result.Outcome = AcquireUnknown
			result.Key = key
			result.HasKey = true
			result.Err = err
			result.Reason = ReasonAdvisoryAcquireUnknown
			result.CloseReports = append(result.CloseReports, excludeConn(conn, budget, now))
			return result
		}

		if !locked {
			result.Busy = true
			result.Key = key
			result.HasKey = true

			if len(acquired) == 0 {
				conn.release()
				result.Outcome = AcquireBusy
				return result
			}

			// Единый механизм освобождения: только подтверждённо
			// захваченные ключи, обратный порядок, соединение в пул лишь
			// после подтверждения.
			report := releaseKeys(conn, acquired, *budget, now)
			result.Release = &report
			if !report.OK {
				result.Outcome = AcquireFailed
				result.BudgetExhausted = report.BudgetExhausted
				result.Err = report.Err()
				result.Reason = report.Reason
				result.CloseReports = append(result.CloseReports, CloseReport{Err: report.CloseError, Reason: report.CloseReason})
				return result
			}
			result.Outcome = AcquireBusy
			return result
		}

		acquired = append(acquired, key)
	}

	result.Outcome = AcquireAcquired
	result.Guard = &Guard{inner: &guard{
		conn:     conn,
		keys:     append([]int64(nil), keys...),
		acquired: acquired,
		state:    stateOwned,
		budget:   *budget,
		now:      now,
	}}
	return result
}

// releaseKeys — единый механизм освобождения для штатного Release и
// частичного захвата. Терминальный дедлайн вычисляется один раз при входе из
// сохранённого остатка и не пополняется. После первой ошибки, false или
// исчерпания дедлайна оставшиеся ключи на этом соединении не разблокируются, а
// Close ограничивается тем же дедлайном.
func releaseKeys(conn dedicatedConn, acquired []int64, budget cleanupBudget, now func() time.Time) ReleaseReport {
	report := ReleaseReport{}
	deadline := budget.terminalDeadline(now)
	for i := len(acquired) - 1; i >= 0; i-- {
		key := acquired[i]

		if budget.remaining <= 0 || !now().Before(deadline) {
			// Дедлайн истёк до следующей SQL-команды: новый бюджет не
			// создаётся, unlock не отправляется.
			report.FailedKey = key
			report.HasFailedKey = true
			report.BudgetExhausted = true
			report.Reason = ReasonAdvisoryCleanupBudgetExhausted
			closeReport := excludeConnBefore(conn, now, deadline)
			report.CloseError = closeReport.Err
			report.CloseReason = closeReport.Reason
			report.Excluded = true
			return report
		}

		ctx, cancel := operationContext(now, deadline, unlockTimeout)
		var unlocked bool
		err := conn.queryRow(ctx, unlockLockSQL, key).Scan(&unlocked)
		cancel()

		if err != nil {
			report.FailedKey = key
			report.HasFailedKey = true
			report.UnlockError = err
			report.Reason = ReasonAdvisoryUnlockFailed
			// Close входит в тот же терминальный дедлайн: новый полный
			// бюджет после неуспешного unlock не выдаётся.
			closeReport := excludeConnBefore(conn, now, deadline)
			report.CloseError = closeReport.Err
			report.CloseReason = closeReport.Reason
			report.Excluded = true
			noteTerminalDeadlineExhaustion(&report, now, deadline)
			return report
		}
		if !unlocked {
			report.FailedKey = key
			report.HasFailedKey = true
			report.UnlockFalse = true
			report.Reason = ReasonAdvisoryUnlockFalse
			closeReport := excludeConnBefore(conn, now, deadline)
			report.CloseError = closeReport.Err
			report.CloseReason = closeReport.Reason
			report.Excluded = true
			noteTerminalDeadlineExhaustion(&report, now, deadline)
			return report
		}
	}

	conn.release()
	report.OK = true
	return report
}

// noteTerminalDeadlineExhaustion фиксирует исчерпание общего терминального
// дедлайна как дополнительный факт отчёта. Первичная причина (ошибка или false
// unlock) и причина Close не перезаписываются.
func noteTerminalDeadlineExhaustion(report *ReleaseReport, now func() time.Time, deadline time.Time) {
	if !now().Before(deadline) {
		report.BudgetExhausted = true
	}
}

func (g *guard) release() ReleaseReport {
	if g == nil {
		return ReleaseReport{UnlockError: ErrGuardNotInitialized}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.state == stateReleased || g.state == stateExcluded {
		return g.report
	}
	if g.state != stateOwned || g.conn == nil || len(g.acquired) == 0 {
		g.state = stateExcluded
		g.report = ReleaseReport{UnlockError: ErrGuardNotInitialized}
		return g.report
	}

	report := releaseKeys(g.conn, g.acquired, g.budget, g.now)
	if report.OK {
		g.state = stateReleased
	} else {
		g.state = stateExcluded
	}
	g.report = report
	return report
}

// exclude изымает соединение из пула и закрывает его. Метод внутренний:
// доменный адаптер получает безопасную категорию отказа Close через
// CloseReport.Reason и ReleaseReport.CloseReason.
func (g *guard) exclude() CloseReport {
	if g == nil {
		return CloseReport{Err: ErrGuardNotInitialized}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.state == stateReleased || g.state == stateExcluded {
		return CloseReport{Err: g.report.CloseError, Reason: g.report.CloseReason}
	}
	if g.state != stateOwned || g.conn == nil {
		g.state = stateExcluded
		g.report = ReleaseReport{UnlockError: ErrGuardNotInitialized}
		return CloseReport{Err: ErrGuardNotInitialized}
	}

	report := excludeConn(g.conn, &g.budget, g.now)
	g.state = stateExcluded
	g.report = ReleaseReport{Excluded: true, CloseError: report.Err, CloseReason: report.Reason}
	if report.Reason != "" {
		g.report.Reason = ReasonAdvisoryConnectionCloseFailed
	}
	return report
}

// cleanupBudget — единый расходуемый бюджет cleanup на цикл владения.
// remaining хранится как оставшаяся длительность: она не уменьшается во время
// владения, не пополняется и не пересоздаётся при повторном Acquire или
// Release.
type cleanupBudget struct {
	remaining time.Duration
}

func newCleanupBudget() cleanupBudget {
	return cleanupBudget{remaining: cleanupBudgetTimeout}
}

// reserveExclusion консервативно списывает резерв за предварительное
// исключение. Даже если Close завершился быстрее, резерв не возвращается.
func (b *cleanupBudget) reserveExclusion(now func() time.Time) (context.Context, context.CancelFunc) {
	allocated := closeTimeout
	if allocated > b.remaining {
		allocated = b.remaining
	}
	if allocated < 0 {
		allocated = 0
	}
	b.remaining -= allocated
	if allocated == 0 {
		return expiredContext()
	}
	return context.WithDeadline(context.Background(), now().Add(allocated))
}

// terminalDeadline — общий дедлайн терминальной фазы, вычисленный один раз
// от момента её начала из сохранённого остатка.
func (b cleanupBudget) terminalDeadline(now func() time.Time) time.Time {
	return now().Add(b.remaining)
}

// operationContext ограничивает одну операцию терминальной фазы: не более
// limit и не более общего дедлайна.
func operationContext(now func() time.Time, deadline time.Time, limit time.Duration) (context.Context, context.CancelFunc) {
	at := now().Add(limit)
	if deadline.Before(at) {
		at = deadline
	}
	return context.WithDeadline(context.Background(), at)
}

// expiredContext возвращает уже истёкший контекст с причиной
// context.DeadlineExceeded. Контракт pgx всё равно закрывает локальный сокет.
func expiredContext() (context.Context, context.CancelFunc) {
	return context.WithDeadline(context.Background(), time.Now().Add(-time.Nanosecond))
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

// excludeConn изымает соединение из пула и закрывает его, списывая
// консервативный резерв за предварительное исключение.
func excludeConn(conn dedicatedConn, budget *cleanupBudget, now func() time.Time) CloseReport {
	raw := conn.hijack()
	ctx, cancel := budget.reserveExclusion(now)
	defer cancel()
	return finishClose(raw, ctx)
}

// excludeConnBefore закрывает соединение в пределах уже вычисленного
// терминального дедлайна и не выделяет новый резерв.
func excludeConnBefore(conn dedicatedConn, now func() time.Time, deadline time.Time) CloseReport {
	raw := conn.hijack()
	ctx, cancel := operationContext(now, deadline, closeTimeout)
	defer cancel()
	return finishClose(raw, ctx)
}

func finishClose(raw closeableConn, ctx context.Context) CloseReport {
	err := raw.Close(ctx)
	report := CloseReport{Err: err}
	if err != nil {
		report.Reason = ReasonAdvisoryConnectionCloseFailed
	}
	return report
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
