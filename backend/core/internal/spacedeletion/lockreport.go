package spacedeletion

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/export"
)

// unlockTimeout ограничивает снятие одной advisory-блокировки. Значение
// сохранено из существующего поведения; общий бюджет cleanup 4 секунды и
// Hijack+Close относятся к разделу 2.
const unlockTimeout = 5 * time.Second

// LockReport — результат освобождения advisory-блокировок прохода.
//
// В разделе 1 отчёт честно фиксирует только фактически выполненные попытки:
// OK == true означает, что каждый выполненный pg_advisory_unlock вернул true.
// Это не доказывает завершение серверной сессии и безопасность возврата
// соединения в пул: Hijack+Close и проверка остатков появятся в разделе 2.
//
// Тип временно размещён в spacedeletion; при реализации pgadvisory он
// переедет туда без изменения смысла полей.
type LockReport struct {
	OK          bool
	FailedKey   int64
	UnlockFalse bool
	UnlockError error
	CloseError  error
	Excluded    bool
}

// passLocker — минимальная тестовая граница захвата и освобождения
// advisory-блокировок. Production-реализация — poolLocker поверх
// *pgxpool.Conn; в разделе 2 её заменит pgadvisory.Guard.
type passLocker interface {
	tryLock(ctx context.Context, key int64) (bool, error)
	unlock(ctx context.Context, key int64) (bool, error)
	release()
}

type poolLocker struct {
	conn *pgxpool.Conn
}

func (l *poolLocker) tryLock(ctx context.Context, key int64) (bool, error) {
	var locked bool
	err := l.conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked)
	return locked, err
}

func (l *poolLocker) unlock(ctx context.Context, key int64) (bool, error) {
	var unlocked bool
	err := l.conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, key).Scan(&unlocked)
	return unlocked, err
}

func (l *poolLocker) release() {
	l.conn.Release()
}

// acquirePoolLocker получает соединение пула и оборачивает его в passLocker.
func (s *Service) acquirePoolLocker(ctx context.Context) (passLocker, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return &poolLocker{conn: conn}, nil
}

// lockCapture — результат захвата блокировок прохода. acquired == false при
// skip или ошибке; outcome хранит конкретную причину пропуска.
type lockCapture struct {
	acquired  bool
	outcome   Outcome
	err       error
	hasReport bool
	report    LockReport
	release   func() LockReport
}

// lockPass берёт advisory-блокировки прохода очистки пространств и сверки
// экспорта на выделенном соединении. Порядок ключей сохранён:
// PurgeLockKey → ReconcileLockKey.
//
// В разделе 1 при ошибке второго захвата первый ключ освобождается как
// раньше, а отчёт фиксирует фактический результат. Безопасное исключение
// соединения (Hijack+Close) и отказ от отдельной разблокировки принадлежат
// разделу 2.
func (s *Service) lockPass(ctx context.Context) lockCapture {
	acquire := s.acquireLocker
	if acquire == nil {
		acquire = s.acquirePoolLocker
	}
	locker, err := acquire(ctx)
	if err != nil {
		return lockCapture{err: unavailable(err)}
	}

	purgeLocked, err := locker.tryLock(ctx, PurgeLockKey)
	if err != nil {
		locker.release()
		return lockCapture{err: unavailable(markLockManagement(err))}
	}
	if !purgeLocked {
		locker.release()
		return lockCapture{outcome: OutcomeSkippedPurgeLock}
	}

	reconcileLocked, err := locker.tryLock(ctx, export.ReconcileLockKey)
	if err != nil {
		report := releaseLocks(locker, []int64{PurgeLockKey})
		locker.release()
		return lockCapture{
			err:       unavailable(markLockManagement(err)),
			hasReport: true,
			report:    report,
		}
	}
	if !reconcileLocked {
		report := releaseLocks(locker, []int64{PurgeLockKey})
		locker.release()
		return lockCapture{
			outcome:   OutcomeSkippedReconcileLock,
			hasReport: true,
			report:    report,
		}
	}

	var (
		once   sync.Once
		report LockReport
	)
	release := func() LockReport {
		once.Do(func() {
			report = releaseLocks(locker, []int64{export.ReconcileLockKey, PurgeLockKey})
			locker.release()
		})
		return report
	}
	return lockCapture{acquired: true, release: release}
}

// releaseLocks освобождает ключи в переданном порядке и честно фиксирует
// первый неуспех. В разделе 1 попытки не прерываются после первой ошибки:
// прежнее поведение сохранено. Раздел 2 добавит остановку и исключение
// соединения.
func releaseLocks(locker passLocker, keys []int64) LockReport {
	report := LockReport{OK: true}
	for _, key := range keys {
		unlockCtx, cancel := context.WithTimeout(context.Background(), unlockTimeout)
		unlocked, err := locker.unlock(unlockCtx, key)
		cancel()
		if err != nil {
			report.OK = false
			report.FailedKey = key
			if report.UnlockError == nil {
				report.UnlockError = err
			}
			continue
		}
		if !unlocked {
			report.OK = false
			report.FailedKey = key
			report.UnlockFalse = true
		}
	}
	return report
}

func skipReason(outcome Outcome) string {
	switch outcome {
	case OutcomeSkippedPurgeLock:
		return "purge_lock_busy"
	case OutcomeSkippedReconcileLock:
		return "reconcile_lock_busy"
	default:
		return ""
	}
}

func lockCaptureReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "context_cancelled"
	case errors.Is(err, errLockManagement):
		return "advisory_acquire_unknown"
	default:
		return "postgres_unavailable"
	}
}

// compile-time проверка production-адаптера.
var _ passLocker = (*poolLocker)(nil)
