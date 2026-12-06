package spacedeletion

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// dueTransitionSteps возвращает тестовую границу перехода с заданным
// результатом. Реальный COMMIT проверяется интеграционно; здесь проверяется
// решение об отправке сигнала по уже подтверждённому результату контракта
// transitionToPurging.
func dueTransitionSteps(transitioned bool, err error) *passSteps {
	return &passSteps{transition: func(context.Context, string) (bool, error) {
		return transitioned, err
	}}
}

// closeFailureReport — отчёт об успешном unlock с ошибкой Close исключённого
// соединения: освобождение не подтверждено, значит сигнал запрещён.
func closeFailureReport() pgadvisory.ReleaseReport {
	return pgadvisory.ReleaseReport{
		OK:          true,
		CloseError:  errors.New("close failed"),
		CloseReason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}
}

// TestCheckDueWakeDecisionMatrix проверяет, что сигнал появляется только при
// подтверждённом переходе и полностью подтверждённом освобождении блокировок.
func TestCheckDueWakeDecisionMatrix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		transitioned bool
		transition   error
		report       pgadvisory.ReleaseReport
		wantToken    bool
		wantCleanup  bool
	}{
		{
			name:         "COMMIT подтверждён, освобождение успешно",
			transitioned: true,
			report:       pgadvisory.ReleaseReport{OK: true},
			wantToken:    true,
		},
		{
			name:         "переход не требовался",
			transitioned: false,
			report:       pgadvisory.ReleaseReport{OK: true},
		},
		{
			name:       "ошибка перехода",
			transition: unavailable(errors.New("transition failed")),
			report:     pgadvisory.ReleaseReport{OK: true},
		},
		{
			name:       "неизвестный результат COMMIT",
			transition: unavailable(errors.New("commit result unknown")),
			report:     pgadvisory.ReleaseReport{OK: true},
		},
		{
			name:         "unlock=false после COMMIT",
			transitioned: true,
			report:       failUnlockFalseReport(),
			wantCleanup:  true,
		},
		{
			name:         "ошибка unlock после COMMIT",
			transitioned: true,
			report:       failUnlockReport(),
			wantCleanup:  true,
		},
		{
			name:         "первый unlock успешен, второй неуспешен",
			transitioned: true,
			report: pgadvisory.ReleaseReport{
				FailedKey:    PurgeLockKey,
				HasFailedKey: true,
				UnlockFalse:  true,
				Excluded:     true,
				Reason:       pgadvisory.ReasonAdvisoryUnlockFalse,
			},
			wantCleanup: true,
		},
		{
			name:         "ошибка Close исключённого соединения",
			transitioned: true,
			report:       closeFailureReport(),
			wantCleanup:  true,
		},
		{
			name:         "исчерпан cleanup-бюджет",
			transitioned: true,
			report:       exhaustedReport(),
			wantCleanup:  true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			release := &fakeRelease{report: test.report}
			service := newPassTestService(acquiredResult(), release.release,
				dueTransitionSteps(test.transitioned, test.transition), 0)

			due, err := service.checkDue(context.Background(), "space-1")
			if test.transition == nil && err != nil {
				t.Fatalf("checkDue вернул ошибку: %v", err)
			}
			if test.transition != nil && !errors.Is(err, test.transition) {
				t.Fatalf("checkDue err = %v, ожидалась ошибка перехода", err)
			}
			if due.Transitioned != test.transitioned {
				t.Fatalf("Transitioned = %t, ожидалось %t", due.Transitioned, test.transitioned)
			}
			if due.CleanupFailed != test.wantCleanup {
				t.Fatalf("CleanupFailed = %t, ожидалось %t", due.CleanupFailed, test.wantCleanup)
			}
			if got := len(service.wake); (got > 0) != test.wantToken {
				t.Fatalf("в канале wake %d токенов, ожидалось наличие=%t", got, test.wantToken)
			}
			if release.calls != 1 {
				t.Fatalf("фактическое освобождение вызвано %d раз, ожидался 1", release.calls)
			}
		})
	}
}

// TestCheckDueDoesNotSignalBeforeCommit проверяет, что во время самого перехода
// канал пуст: сигнал отправляется только после возврата подтверждённого
// результата.
func TestCheckDueDoesNotSignalBeforeCommit(t *testing.T) {
	t.Parallel()

	var service *Service
	service = newPassTestService(acquiredResult(),
		(&fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}).release,
		&passSteps{transition: func(context.Context, string) (bool, error) {
			if got := len(service.wake); got != 0 {
				t.Errorf("до подтверждения COMMIT в канале %d токенов", got)
			}
			return true, nil
		}}, 0)

	if _, err := service.checkDue(context.Background(), "space-1"); err != nil {
		t.Fatalf("checkDue вернул ошибку: %v", err)
	}
	if got := len(service.wake); got != 1 {
		t.Fatalf("после подтверждённого перехода в канале %d токенов, ожидался 1", got)
	}
}

// TestCheckDueDoesNotSignalBeforeRelease проверяет порядок «release → сигнал»:
// пока освобождение не завершено, токена нет.
func TestCheckDueDoesNotSignalBeforeRelease(t *testing.T) {
	t.Parallel()

	releaseStarted := make(chan struct{})
	allowRelease := make(chan struct{})
	release := func() pgadvisory.ReleaseReport {
		close(releaseStarted)
		<-allowRelease
		return pgadvisory.ReleaseReport{OK: true}
	}

	service := newPassTestService(acquiredResult(), release, dueTransitionSteps(true, nil), 0)
	done := make(chan dueResult, 1)
	go func() {
		result, _ := service.checkDue(context.Background(), "space-1")
		done <- result
	}()

	<-releaseStarted
	if got := len(service.wake); got != 0 {
		t.Fatalf("до завершения release в канале %d токенов", got)
	}
	close(allowRelease)

	result := <-done
	if !result.Transitioned {
		t.Fatal("подтверждённый переход потерян")
	}
	if got := len(service.wake); got != 1 {
		t.Fatalf("после успешного release в канале %d токенов, ожидался 1", got)
	}
}

// TestCheckDueCancelledParentAfterCommitStillSignals проверяет независимость
// отправки от контекста HTTP-запроса: отмена после подтверждённого перехода не
// отменяет ни освобождение, ни сигнал.
func TestCheckDueCancelledParentAfterCommitStillSignals(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	service := newPassTestService(acquiredResult(),
		(&fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}).release,
		&passSteps{transition: func(context.Context, string) (bool, error) {
			cancel()
			return true, nil
		}}, 0)

	due, err := service.checkDue(ctx, "space-1")
	if err != nil {
		t.Fatalf("checkDue вернул ошибку после подтверждённого COMMIT: %v", err)
	}
	if !due.Transitioned {
		t.Fatal("подтверждённый переход потерян при отмене контекста")
	}
	if due.CleanupFailed {
		t.Fatal("успешное освобождение объявлено неуспешным")
	}
	if got := len(service.wake); got != 1 {
		t.Fatalf("при отменённом контексте в канале %d токенов, ожидался 1", got)
	}
}

// TestCheckDueRepeatedWithoutTransitionDoesNotSignal проверяет, что повторная
// проверка без нового фактического перехода не создаёт второй сигнал.
func TestCheckDueRepeatedWithoutTransitionDoesNotSignal(t *testing.T) {
	t.Parallel()

	transitioned := true
	service := newPassTestService(acquiredResult(),
		(&fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}).release,
		&passSteps{transition: func(context.Context, string) (bool, error) {
			if transitioned {
				transitioned = false
				return true, nil
			}
			return false, nil
		}}, 0)

	if _, err := service.checkDue(context.Background(), "space-1"); err != nil {
		t.Fatalf("первый checkDue вернул ошибку: %v", err)
	}
	if got := len(service.wake); got != 1 {
		t.Fatalf("после первого перехода в канале %d токенов, ожидался 1", got)
	}
	receiveWakeToken(t, service)

	if _, err := service.checkDue(context.Background(), "space-1"); err != nil {
		t.Fatalf("повторный checkDue вернул ошибку: %v", err)
	}
	if got := len(service.wake); got != 0 {
		t.Fatalf("без нового перехода в канале %d токенов, ожидалось 0", got)
	}
}

// TestCheckDueBusyOrFailedCaptureDoesNotSignal покрывает запрет сигнала при
// занятой блокировке и ошибке захвата.
func TestCheckDueBusyOrFailedCaptureDoesNotSignal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result pgadvisory.AcquireResult
	}{
		{
			name: "первая блокировка занята",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     PurgeLockKey,
				HasKey:  true,
			},
		},
		{
			name: "вторая блокировка занята",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     export.ReconcileLockKey,
				HasKey:  true,
				Release: &pgadvisory.ReleaseReport{OK: true},
			},
		},
		{
			name: "ошибка захвата",
			result: pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireUnknown,
				Err:     errors.New("acquire failed"),
				Reason:  pgadvisory.ReasonAdvisoryAcquireUnknown,
			},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			service := newPassTestService(test.result, nil, &passSteps{
				transition: func(context.Context, string) (bool, error) {
					calls++
					return true, nil
				},
			}, 0)

			_, _ = service.checkDue(context.Background(), "space-1")
			if calls != 0 {
				t.Fatalf("переход выполнен %d раз при неуспешном захвате", calls)
			}
			if got := len(service.wake); got != 0 {
				t.Fatalf("при неуспешном захвате в канале %d токенов", got)
			}
		})
	}
}

// TestCheckDueDoesNotRunPhysicalPurge проверяет границу HTTP и физической
// очистки: проверка срока выполняет только транзакцию перехода.
func TestCheckDueDoesNotRunPhysicalPurge(t *testing.T) {
	t.Parallel()

	purgeCalls := 0
	service := newPassTestService(acquiredResult(),
		(&fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}).release,
		&passSteps{
			transition: func(context.Context, string) (bool, error) { return true, nil },
			purge: func(context.Context, string) (bool, error) {
				purgeCalls++
				return true, nil
			},
		}, 0)

	if _, err := service.checkDue(context.Background(), "space-1"); err != nil {
		t.Fatalf("checkDue вернул ошибку: %v", err)
	}
	if purgeCalls != 0 {
		t.Fatalf("CheckDue выполнил физическую очистку %d раз", purgeCalls)
	}
}

// TestProcessPassDoesNotSignalWake проверяет, что переход внутри прохода не
// создаёт отдельный сигнал: тот же проход продолжает очистку.
func TestProcessPassDoesNotSignalWake(t *testing.T) {
	t.Parallel()

	service := acquiredService(pgadvisory.ReleaseReport{OK: true}, &passSteps{
		pendingIDs: func(context.Context) ([]string, error) { return []string{"space-1"}, nil },
		purgingIDs: func(context.Context) ([]string, error) { return []string{"space-1"}, nil },
		transition: func(context.Context, string) (bool, error) { return true, nil },
		purge:      func(context.Context, string) (bool, error) { return true, nil },
	}, 0)

	result := service.processPass(context.Background(), TriggerTick, 0, nil)
	if result.Outcome != OutcomeSucceeded || result.Purged != 1 {
		t.Fatalf("проход = %q purged=%d, ожидался succeeded с одним пространством",
			result.Outcome, result.Purged)
	}
	if got := len(service.wake); got != 0 {
		t.Fatalf("ProcessPass отправил %d сигналов, ожидалось 0", got)
	}
}

// TestCheckDueReleaseIsIdempotent проверяет, что явное освобождение перед
// сигналом и отложенная страховка не выполняют фактическую разблокировку дважды.
func TestCheckDueReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	service := newPassTestService(acquiredResult(), release.release,
		dueTransitionSteps(true, nil), 0)

	if _, err := service.checkDue(context.Background(), "space-1"); err != nil {
		t.Fatalf("checkDue вернул ошибку: %v", err)
	}
	if release.calls != 1 {
		t.Fatalf("освобождение выполнено %d раз, ожидался 1", release.calls)
	}
}

// TestCheckDueCommitErrorIsNeitherSuccessNorRollback проверяет задачу 3.2:
// ошибка COMMIT, включая неизвестный результат, не даёт сигнала и не
// объявляется ни успешным переходом, ни компенсирующим откатом. Компенсации в
// production-коде нет, поэтому тест фиксирует единственное обращение к переходу
// и отсутствие физической очистки.
func TestCheckDueCommitErrorIsNeitherSuccessNorRollback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
	}{
		{
			name: "ошибка COMMIT",
			err:  fmt.Errorf("%w: ошибка фиксации перехода", ErrUnavailable),
		},
		{
			name: "неизвестный результат COMMIT",
			err:  fmt.Errorf("%w: результат фиксации неизвестен", ErrUnavailable),
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			transitions, purges := 0, 0
			release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
			service := newPassTestService(acquiredResult(), release.release, &passSteps{
				transition: func(context.Context, string) (bool, error) {
					transitions++
					return false, test.err
				},
				purge: func(context.Context, string) (bool, error) {
					purges++
					return true, nil
				},
			}, 0)

			due, err := service.checkDue(context.Background(), "space-1")
			if !errors.Is(err, test.err) {
				t.Fatalf("checkDue err = %v, ожидалась ошибка перехода", err)
			}
			if due.Transitioned {
				t.Fatal("ошибка COMMIT объявлена переходом")
			}
			if due.CleanupFailed {
				t.Fatal("ошибка перехода объявлена cleanup-сбоем")
			}
			if transitions != 1 {
				t.Fatalf("переход выполнен %d раз, ожидался 1", transitions)
			}
			if purges != 0 {
				t.Fatalf("при ошибке COMMIT выполнена физическая очистка %d раз", purges)
			}
			if release.calls != 1 {
				t.Fatalf("страховочное освобождение вызвано %d раз, ожидался 1", release.calls)
			}
			if got := len(service.wake); got != 0 {
				t.Fatalf("при ошибке COMMIT в канале %d токенов", got)
			}
		})
	}
}
