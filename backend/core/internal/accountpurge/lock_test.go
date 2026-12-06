package accountpurge

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/pgadvisory"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

type fakeRelease struct {
	report pgadvisory.ReleaseReport
	calls  int
}

func (f *fakeRelease) release() pgadvisory.ReleaseReport {
	f.calls++
	return f.report
}

func testService(result pgadvisory.AcquireResult, release func() pgadvisory.ReleaseReport,
	steps *passSteps,
) *Service {
	return &Service{
		options: DefaultOptions(),
		acquireGuard: func(context.Context) (pgadvisory.AcquireResult, func() pgadvisory.ReleaseReport) {
			return result, release
		},
		steps: steps,
	}
}

func countSteps(calls *int, due []string, purge func(context.Context, string) (bool, error)) *passSteps {
	return &passSteps{
		due: func(context.Context) ([]string, error) {
			*calls++
			return due, nil
		},
		purge: func(ctx context.Context, accountID string) (bool, error) {
			*calls++
			return purge(ctx, accountID)
		},
	}
}

func acquiredResult() pgadvisory.AcquireResult {
	return pgadvisory.AcquireResult{Outcome: pgadvisory.AcquireAcquired}
}

func TestPassLockKeysOrder(t *testing.T) {
	t.Parallel()

	want := []int64{spacedeletion.PurgeLockKey, export.ReconcileLockKey}
	got := passLockKeys()
	if len(got) != len(want) {
		t.Fatalf("ключей %d, ожидалось %d: %v", len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("порядок ключей = %v, ожидался %v", got, want)
		}
	}
}

func TestProcessDueAcquiredRunsDomainWork(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(acquiredResult(), release.release, steps).
		ProcessDue(context.Background(), nil)
	if err != nil {
		t.Fatalf("ProcessDue вернул ошибку: %v", err)
	}
	if purged != 1 {
		t.Fatalf("очищено %d аккаунтов, ожидался 1", purged)
	}
	if release.calls != 1 {
		t.Fatalf("Release вызван %d раз, ожидался 1", release.calls)
	}
}

func TestProcessDueBusySkipsWithoutDomainWork(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		key    int64
		report *pgadvisory.ReleaseReport
	}{
		{name: "первый ключ занят", key: spacedeletion.PurgeLockKey},
		{
			name:   "второй ключ занят, первый освобождён",
			key:    export.ReconcileLockKey,
			report: &pgadvisory.ReleaseReport{OK: true},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			steps := countSteps(&calls, []string{testAccountID},
				func(context.Context, string) (bool, error) { return true, nil })
			result := pgadvisory.AcquireResult{
				Outcome: pgadvisory.AcquireBusy,
				Busy:    true,
				Key:     test.key,
				HasKey:  true,
				Release: test.report,
			}

			purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
			if err != nil {
				t.Fatalf("занятость ключа вернула ошибку: %v", err)
			}
			if purged != 0 {
				t.Fatalf("при занятости очищено %d аккаунтов", purged)
			}
			if calls != 0 {
				t.Fatalf("доменные шаги вызваны %d раз при занятости", calls)
			}
		})
	}
}

func TestProcessDueBusyWithCleanupFailureIsNotSkip(t *testing.T) {
	t.Parallel()

	unlockErr := errors.New("unlock failed")
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireFailed,
		Busy:    true,
		Key:     export.ReconcileLockKey,
		HasKey:  true,
		Release: &pgadvisory.ReleaseReport{
			FailedKey:    spacedeletion.PurgeLockKey,
			HasFailedKey: true,
			UnlockError:  unlockErr,
			Excluded:     true,
			Reason:       pgadvisory.ReasonAdvisoryUnlockFailed,
		},
		Reason: pgadvisory.ReasonAdvisoryUnlockFailed,
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil {
		t.Fatal("неуспешное частичное освобождение объявлено пропуском")
	}
	if purged != 0 {
		t.Fatalf("очищено %d аккаунтов при ошибке cleanup", purged)
	}
	if calls != 0 {
		t.Fatalf("доменные шаги вызваны %d раз при ошибке захвата", calls)
	}
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, pgadvisory.ErrUnlockFailed) {
		t.Fatalf("err = %v, потеряна безопасная причина", err)
	}
}

func TestProcessDueUnknownAcquireIsError(t *testing.T) {
	t.Parallel()

	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireUnknown,
		Key:     spacedeletion.PurgeLockKey,
		HasKey:  true,
		Err:     errors.New("result unknown"),
		Reason:  pgadvisory.ReasonAdvisoryAcquireUnknown,
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ожидалась безопасная ошибка", purged, err)
	}
	if purged != 0 || calls != 0 {
		t.Fatalf("purged=%d, вызовов доменных шагов=%d; ожидалось 0/0", purged, calls)
	}
}

func TestProcessDueAcquireFailureDoesNotRunCleanupOrWork(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireFailed,
		Err:     &pgconn.PgError{Code: "08006"},
		Reason:  pgadvisory.ReasonPostgresUnavailable,
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, release.release, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ожидалась ErrUnavailable", purged, err)
	}
	if release.calls != 0 {
		t.Fatalf("Release вызван %d раз при отказе получения соединения", release.calls)
	}
	if calls != 0 {
		t.Fatalf("доменные шаги вызваны %d раз до захвата", calls)
	}
}

func TestProcessDueResidualCheckErrorNotMaskedByClose(t *testing.T) {
	t.Parallel()

	// Достижимый production-путь pgadvisory.Acquire: ошибка read-only проверки
	// остатков даёт AcquireFailed с Reason=advisory_acquire_unknown, непустым
	// Err и уже исключённым соединением. Успешный Close в CloseReports не
	// превращает проход в штатный пропуск, не теряет первичную причину и не
	// освобождает исключённое соединение повторно. Контрольный сценарий
	// штатной отмены после успешного исключения (Reason пуст) —
	// TestProcessDueCancelledAfterExclusionIsNotCleanupFailure.
	const secret = "synthetic-secret"
	checkErr := errors.New("residual check failed " + secret)
	result := pgadvisory.AcquireResult{
		Outcome:      pgadvisory.AcquireFailed,
		Err:          checkErr,
		Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
		CloseReports: []pgadvisory.CloseReport{{}},
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })
	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}

	purged, err := testService(result, release.release, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ошибка проверки остатков объявлена пропуском", purged, err)
	}
	if !errors.Is(err, checkErr) {
		t.Fatalf("err = %v, потеряна первичная причина проверки остатков", err)
	}
	if purged != 0 || calls != 0 {
		t.Fatalf("purged=%d, вызовов доменных шагов=%d; ожидалось 0/0", purged, calls)
	}
	if release.calls != 0 {
		t.Fatalf("исключённое соединение освобождено повторно %d раз", release.calls)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("ошибка содержит синтетический секрет %q: %v", secret, err)
	}

	var logged bytes.Buffer
	logSafe(slog.New(slog.NewTextHandler(&logged, nil)), "проход не выполнен", accountpurgeReason(err))
	if strings.Contains(logged.String(), secret) {
		t.Fatalf("журнал содержит синтетический секрет %q: %s", secret, logged.String())
	}
}

func TestProcessDueAcquireUnknownAfterSuccessfulCloseIsNotSkip(t *testing.T) {
	t.Parallel()

	// Изоляция дефекта: единственный сигнал неуспеха — исход захвата и причина.
	// Успешный Close не должен превращать неизвестный захват в пропуск.
	result := pgadvisory.AcquireResult{
		Outcome:      pgadvisory.AcquireUnknown,
		Reason:       pgadvisory.ReasonAdvisoryAcquireUnknown,
		CloseReports: []pgadvisory.CloseReport{{}},
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), успешный Close замаскировал неизвестный захват", purged, err)
	}
	if purged != 0 || calls != 0 {
		t.Fatalf("purged=%d, вызовов=%d; ожидалось 0/0", purged, calls)
	}
}

func TestProcessDueResidualRetryThenWork(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	result := pgadvisory.AcquireResult{
		Outcome:      pgadvisory.AcquireAcquired,
		Attempts:     2,
		CloseReports: []pgadvisory.CloseReport{{}},
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, release.release, steps).ProcessDue(context.Background(), nil)
	if err != nil {
		t.Fatalf("успешная повторная попытка вернула ошибку: %v", err)
	}
	if purged != 1 {
		t.Fatalf("очищено %d аккаунтов, ожидался 1", purged)
	}
	if release.calls != 1 {
		t.Fatalf("Release вызван %d раз, ожидался 1", release.calls)
	}
}

func TestProcessDueReleaseFailureIsSafeError(t *testing.T) {
	t.Parallel()

	unlockErr := errors.New("unlock failed")
	closeErr := errors.New("close failed")

	tests := []struct {
		name    string
		report  pgadvisory.ReleaseReport
		wantErr error
	}{
		{
			name: "UnlockFalse",
			report: pgadvisory.ReleaseReport{
				FailedKey: spacedeletion.PurgeLockKey, HasFailedKey: true,
				UnlockFalse: true, Excluded: true, Reason: pgadvisory.ReasonAdvisoryUnlockFalse,
			},
			wantErr: pgadvisory.ErrUnlockFalse,
		},
		{
			name: "UnlockError",
			report: pgadvisory.ReleaseReport{
				FailedKey: spacedeletion.PurgeLockKey, HasFailedKey: true,
				UnlockError: unlockErr, Excluded: true, Reason: pgadvisory.ReasonAdvisoryUnlockFailed,
			},
			wantErr: pgadvisory.ErrUnlockFailed,
		},
		{
			name: "CloseError",
			report: pgadvisory.ReleaseReport{
				CloseError: closeErr, Excluded: true,
				CloseReason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
			},
			wantErr: pgadvisory.ErrCloseFailed,
		},
		{
			name: "BudgetExhausted",
			report: pgadvisory.ReleaseReport{
				BudgetExhausted: true, Excluded: true,
				Reason: pgadvisory.ReasonAdvisoryCleanupBudgetExhausted,
			},
			wantErr: pgadvisory.ErrCleanupBudgetExhausted,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			release := &fakeRelease{report: test.report}
			calls := 0
			steps := countSteps(&calls, []string{testAccountID},
				func(context.Context, string) (bool, error) { return true, nil })

			purged, err := testService(acquiredResult(), release.release, steps).
				ProcessDue(context.Background(), nil)
			if err == nil || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("ProcessDue = (%d, %v), ожидалась безопасная ошибка", purged, err)
			}
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("err = %v, потеряна причина %v", err, test.wantErr)
			}
			if purged != 1 {
				t.Fatalf("очищено %d аккаунтов, ожидался 1 несмотря на ошибку cleanup", purged)
			}
		})
	}
}

func TestProcessDueCleanupRunsAfterParentCancellation(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	calls := 0
	steps := &passSteps{
		due: func(context.Context) ([]string, error) {
			calls++
			return nil, ErrUnavailable
		},
		purge: func(context.Context, string) (bool, error) {
			calls++
			return false, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	purged, err := testService(acquiredResult(), release.release, steps).ProcessDue(ctx, nil)
	if release.calls != 1 {
		t.Fatalf("Release вызван %d раз, ожидался один вызов при отмене родителя", release.calls)
	}
	if purged != 0 || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ожидались (0, ErrUnavailable)", purged, err)
	}
}

func TestProcessDueLocalDeadlineIsSafeError(t *testing.T) {
	t.Parallel()

	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireUnknown,
		Err:     context.DeadlineExceeded,
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ожидалась безопасная ошибка с DeadlineExceeded", purged, err)
	}
	if purged != 0 || calls != 0 {
		t.Fatalf("purged=%d, вызовов=%d; ожидалось 0/0", purged, calls)
	}
}

func TestLockReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{OK: true}}
	capture := testService(acquiredResult(), release.release, nil).
		lockPass(context.Background())

	first := capture.release()
	second := capture.release()
	if release.calls != 1 {
		t.Fatalf("Release вызван %d раз, ожидался 1", release.calls)
	}
	if first != second {
		t.Fatalf("повторный release вернул другой отчёт: %+v != %+v", first, second)
	}
}

func TestProcessDueKeepsDomainAndCleanupCauses(t *testing.T) {
	t.Parallel()

	domainErr := errors.New("domain failure")
	unlockErr := errors.New("unlock failure")
	release := &fakeRelease{report: pgadvisory.ReleaseReport{
		FailedKey: spacedeletion.PurgeLockKey, HasFailedKey: true,
		UnlockError: unlockErr, Excluded: true,
		Reason: pgadvisory.ReasonAdvisoryUnlockFailed,
	}}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return false, domainErr })

	purged, err := testService(acquiredResult(), release.release, steps).
		ProcessDue(context.Background(), nil)
	if purged != 0 {
		t.Fatalf("очищено %d аккаунтов при доменной ошибке", purged)
	}
	if !errors.Is(err, domainErr) {
		t.Fatalf("err = %v, потеряна первичная доменная ошибка", err)
	}
	if !errors.Is(err, pgadvisory.ErrUnlockFailed) {
		t.Fatalf("err = %v, потеряна причина cleanup", err)
	}
}

func TestProcessDuePartialProgressSurvivesCleanupError(t *testing.T) {
	t.Parallel()

	release := &fakeRelease{report: pgadvisory.ReleaseReport{
		FailedKey: export.ReconcileLockKey, HasFailedKey: true,
		UnlockFalse: true, Excluded: true,
		Reason: pgadvisory.ReasonAdvisoryUnlockFalse,
	}}
	calls := 0
	steps := countSteps(&calls, []string{"a", "b"},
		func(_ context.Context, accountID string) (bool, error) {
			return accountID == "a", nil
		})

	purged, err := testService(acquiredResult(), release.release, steps).
		ProcessDue(context.Background(), nil)
	if purged != 1 {
		t.Fatalf("очищено %d аккаунтов, ожидался 1", purged)
	}
	if !errors.Is(err, pgadvisory.ErrUnlockFalse) {
		t.Fatalf("err = %v, потеряна причина cleanup", err)
	}
}

func TestProcessDueCancelledAfterExclusionIsNotCleanupFailure(t *testing.T) {
	t.Parallel()

	// Штатная отмена после успешного предварительного исключения: соединение
	// закрыто, ключи не удерживаются, поэтому ошибка отмены не должна
	// приобретать категорию ошибки управления блокировками.
	result := pgadvisory.AcquireResult{
		Outcome:      pgadvisory.AcquireFailed,
		Err:          context.Canceled,
		CloseReports: []pgadvisory.CloseReport{{}},
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, context.Canceled) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ожидалась безопасная ошибка с context.Canceled", purged, err)
	}
	if errors.Is(err, errLockManagement) {
		t.Fatalf("штатная отмена после успешного исключения объявлена ошибкой cleanup: %v", err)
	}
	if purged != 0 || calls != 0 {
		t.Fatalf("purged=%d, вызовов=%d; ожидалось 0/0", purged, calls)
	}
}

func TestProcessDueCleanupErrorTextStaysSafe(t *testing.T) {
	t.Parallel()

	const raw = "password=synthetic-secret postgres://user:token@db/familyspace object_key=exports/artifact.zip"
	release := &fakeRelease{report: pgadvisory.ReleaseReport{
		FailedKey: export.ReconcileLockKey, HasFailedKey: true,
		UnlockError: errors.New(raw), Excluded: true,
		Reason:      pgadvisory.ReasonAdvisoryUnlockFailed,
		CloseError:  errors.New(raw),
		CloseReason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
	}}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(acquiredResult(), release.release, steps).
		ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, ErrUnavailable) ||
		!errors.Is(err, pgadvisory.ErrUnlockFailed) || !errors.Is(err, pgadvisory.ErrCloseFailed) {
		t.Fatalf("ProcessDue = (%d, %v), потеряна безопасная причина", purged, err)
	}
	if purged != 1 {
		t.Fatalf("очищено %d аккаунтов, ожидался 1", purged)
	}
	for _, marker := range []string{"synthetic-secret", "token@db", "object_key"} {
		if strings.Contains(err.Error(), marker) {
			t.Fatalf("объединённая ошибка содержит синтетический секрет %q: %v", marker, err)
		}
	}

	var logged bytes.Buffer
	logSafe(slog.New(slog.NewTextHandler(&logged, nil)), "проход не выполнен", accountpurgeReason(err))
	for _, marker := range []string{"synthetic-secret", "token@db", "object_key"} {
		if strings.Contains(logged.String(), marker) {
			t.Fatalf("журнал содержит синтетический секрет %q: %s", marker, logged.String())
		}
	}
}

func TestProcessDueSyntheticSecretsStayHidden(t *testing.T) {
	t.Parallel()

	const (
		password = "password=synthetic-secret"
		dsn      = "postgres://user:token@db/familyspace"
		account  = "account_id=11111111-1111-1111-1111-111111111111"
		key      = "object_key=exports/11111111/artifact.zip"
	)
	raw := errors.New(strings.Join([]string{password, dsn, account, key}, " "))
	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireUnknown,
		Err:     raw,
		Reason:  pgadvisory.ReasonAdvisoryAcquireUnknown,
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil {
		t.Fatal("неизвестный захват вернул успех")
	}
	for _, marker := range []string{"synthetic-secret", "token@db", "account_id", "object_key"} {
		if strings.Contains(err.Error(), marker) {
			t.Fatalf("ошибка содержит синтетический секрет %q: %v", marker, err)
		}
	}

	var logged bytes.Buffer
	logSafe(slog.New(slog.NewTextHandler(&logged, nil)), "проход не выполнен", accountpurgeReason(err))
	for _, marker := range []string{"synthetic-secret", "token@db", "account_id", "object_key"} {
		if strings.Contains(logged.String(), marker) {
			t.Fatalf("журнал содержит синтетический секрет %q: %s", marker, logged.String())
		}
	}
	if purged != 0 || calls != 0 {
		t.Fatalf("purged=%d, вызовов=%d; ожидалось 0/0", purged, calls)
	}
}

func TestProcessDueAcquiredWithoutReleaseRejected(t *testing.T) {
	t.Parallel()

	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(acquiredResult(), nil, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue = (%d, %v), ожидалась безопасная ошибка", purged, err)
	}
	if calls != 0 {
		t.Fatalf("доменные шаги вызваны %d раз без терминального освобождения", calls)
	}
}

func TestAcquireBusyWithCloseErrorIsNotSkip(t *testing.T) {
	t.Parallel()

	result := pgadvisory.AcquireResult{
		Outcome: pgadvisory.AcquireBusy,
		Busy:    true,
		Key:     spacedeletion.PurgeLockKey,
		HasKey:  true,
		CloseReports: []pgadvisory.CloseReport{{
			Err:    errors.New("close failed"),
			Reason: pgadvisory.ReasonAdvisoryConnectionCloseFailed,
		}},
	}
	calls := 0
	steps := countSteps(&calls, []string{testAccountID},
		func(context.Context, string) (bool, error) { return true, nil })

	purged, err := testService(result, nil, steps).ProcessDue(context.Background(), nil)
	if err == nil || !errors.Is(err, pgadvisory.ErrCloseFailed) {
		t.Fatalf("ProcessDue = (%d, %v), ошибка Close маскирована пропуском", purged, err)
	}
	if calls != 0 {
		t.Fatalf("доменные шаги вызваны %d раз при ошибке Close", calls)
	}
}
