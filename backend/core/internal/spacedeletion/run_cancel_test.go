package spacedeletion

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// TestRunDoesNotStartPassAfterCancellation фиксирует сценарий §9.3.8.7.5 №10:
// завершённый родитель не запускает первый проход.
func TestRunDoesNotStartPassAfterCancellation(t *testing.T) {
	var passes atomic.Int32
	service := NewWithOptions(nil, nil, time.Now, Options{Interval: time.Hour})
	service.passSteps = &passSteps{
		pendingIDs: func(context.Context) ([]string, error) {
			passes.Add(1)
			return nil, nil
		},
		purgingIDs: func(context.Context) ([]string, error) { return nil, nil },
	}
	service.acquireGuard = func(context.Context) (pgadvisory.AcquireResult, lockRelease) {
		return pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired},
			func() pgadvisory.ReleaseReport { return pgadvisory.ReleaseReport{OK: true} }
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service.Run(ctx, nil)

	if passes.Load() != 0 {
		t.Fatalf("отменённый контекст запустил %d проходов", passes.Load())
	}
}

// TestRunStopsAfterCancellationDuringPass проверяет сценарий №2: отмена во
// время прохода не запускает второй проход, а освобождение блокировок
// выполняется.
func TestRunStopsAfterCancellationDuringPass(t *testing.T) {
	started := make(chan struct{})
	released := make(chan struct{}, 1)
	var passes atomic.Int32

	service := NewWithOptions(nil, nil, time.Now, Options{Interval: time.Hour})
	service.passSteps = &passSteps{
		pendingIDs: func(ctx context.Context) ([]string, error) {
			passes.Add(1)
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	service.acquireGuard = func(context.Context) (pgadvisory.AcquireResult, lockRelease) {
		return pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired},
			func() pgadvisory.ReleaseReport {
				select {
				case released <- struct{}{}:
				default:
				}
				return pgadvisory.ReleaseReport{OK: true}
			}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		service.Run(ctx, nil)
		close(done)
	}()

	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run не завершился после отмены")
	}
	if passes.Load() != 1 {
		t.Fatalf("проходов=%d, ожидался ровно один", passes.Load())
	}
	select {
	case <-released:
	default:
		t.Fatal("освобождение блокировок не выполнено после отмены")
	}
}
