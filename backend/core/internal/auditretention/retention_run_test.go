package auditretention

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// TestRunEveryDoesNotStartPassAfterCancellation фиксирует сценарий §9.3.8.7.5
// №10: завершённый родитель не запускает первый проход.
func TestRunEveryDoesNotStartPassAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var passes atomic.Int32
	runEvery(ctx, time.Hour, func() { passes.Add(1) })
	if passes.Load() != 0 {
		t.Fatalf("отменённый контекст запустил %d проходов", passes.Load())
	}
}

// TestRunEveryStopsAfterCancelInPass проверяет, что отмена во время прохода не
// запускает второй проход.
func TestRunEveryStopsAfterCancelInPass(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var passes atomic.Int32
	runEvery(ctx, time.Hour, func() {
		passes.Add(1)
		cancel()
	})
	if passes.Load() != 1 {
		t.Fatalf("проходов=%d, ожидался ровно один", passes.Load())
	}
}

// TestRunEveryRepeatsUntilCancel проверяет штатный проход по интервалу и
// завершение цикла после отмены.
func TestRunEveryRepeatsUntilCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	passes := make(chan struct{}, 10)
	done := make(chan struct{})
	go func() {
		runEvery(ctx, 5*time.Millisecond, func() {
			select {
			case passes <- struct{}{}:
			default:
			}
		})
		close(done)
	}()
	for range 2 {
		select {
		case <-passes:
		case <-time.After(2 * time.Second):
			t.Fatal("проход по интервалу не выполнен")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runEvery не завершился после отмены")
	}
}
