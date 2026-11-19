package health

import (
	"context"
	"errors"
	"testing"
)

func TestEvaluate(t *testing.T) {
	t.Parallel()

	passingDatabase := Check{Name: "database", Probe: func(context.Context) error { return nil }}
	failingStorage := Check{
		Name: "storage",
		Probe: func(context.Context) error {
			return errors.New("бакет недоступен")
		},
	}

	tests := []struct {
		name        string
		checker     *Checker
		wantStatus  string
		wantStates  []string
		wantDetails []string
	}{
		{
			name:       "проверки не объявлены",
			checker:    NewChecker(),
			wantStatus: StatusDegraded,
		},
		{
			name:       "все проверки пройдены",
			checker:    NewChecker(passingDatabase),
			wantStatus: StatusOK,
			wantStates: []string{CheckOK},
		},
		{
			name:        "одна проверка не пройдена",
			checker:     NewChecker(passingDatabase, failingStorage),
			wantStatus:  StatusDegraded,
			wantStates:  []string{CheckOK, CheckFailed},
			wantDetails: []string{"", "бакет недоступен"},
		},
		{
			name:        "проверка не интегрирована",
			checker:     NewChecker(Pending("storage")),
			wantStatus:  StatusDegraded,
			wantStates:  []string{CheckNotIntegrated},
			wantDetails: []string{"проверка не интегрирована в этой сборке"},
		},
		{
			name:       "часть проверок интегрирована и пройдена",
			checker:    NewChecker(passingDatabase, Pending("storage")),
			wantStatus: StatusOK,
			wantStates: []string{CheckOK, CheckNotIntegrated},
		},
		{
			name:       "интегрированная проверка не пройдена при неинтегрированной соседней",
			checker:    NewChecker(Check{Name: "database", Probe: func(context.Context) error { return errors.New("нет связи") }}, Pending("storage")),
			wantStatus: StatusDegraded,
			wantStates: []string{CheckFailed, CheckNotIntegrated},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := test.checker.Evaluate(context.Background())

			if report.Status != test.wantStatus {
				t.Fatalf("статус = %q, ожидался %q", report.Status, test.wantStatus)
			}
			if report.OK() != (test.wantStatus == StatusOK) {
				t.Fatalf("OK() = %v при статусе %q", report.OK(), report.Status)
			}
			if len(report.Checks) != len(test.wantStates) {
				t.Fatalf("получено %d проверок, ожидалось %d", len(report.Checks), len(test.wantStates))
			}
			for i, want := range test.wantStates {
				if report.Checks[i].State != want {
					t.Fatalf("состояние проверки %q = %q, ожидалось %q", report.Checks[i].Name, report.Checks[i].State, want)
				}
			}
			for i, want := range test.wantDetails {
				if report.Checks[i].Detail != want {
					t.Fatalf("detail проверки %q = %q, ожидалось %q", report.Checks[i].Name, report.Checks[i].Detail, want)
				}
			}
		})
	}
}

func TestEvaluatePassesProbeContext(t *testing.T) {
	t.Parallel()

	type contextKey string
	const key contextKey = "key"
	ctx := context.WithValue(context.Background(), key, "value")

	checker := NewChecker(Check{
		Name: "probe",
		Probe: func(probeCtx context.Context) error {
			if probeCtx.Value(key) != "value" {
				return errors.New("контекст не передан")
			}
			return nil
		},
	})

	if report := checker.Evaluate(ctx); !report.OK() {
		t.Fatalf("контекст не передан в проверку: %+v", report)
	}
}

// TestEvaluateDependencyMatrix проверяет четыре сочетания состояний
// PostgreSQL и хранилища на контролируемых probe-функциях.
func TestEvaluateDependencyMatrix(t *testing.T) {
	t.Parallel()

	databaseErr := errors.New("PostgreSQL недоступен")
	storageErr := errors.New("хранилище недоступно")

	probe := func(err error) func(context.Context) error {
		return func(context.Context) error { return err }
	}

	tests := []struct {
		name       string
		database   error
		storage    error
		wantStatus string
		wantStates []string
	}{
		{
			name:       "обе зависимости доступны",
			wantStatus: StatusOK,
			wantStates: []string{CheckOK, CheckOK},
		},
		{
			name:       "недоступна только PostgreSQL",
			database:   databaseErr,
			wantStatus: StatusDegraded,
			wantStates: []string{CheckFailed, CheckOK},
		},
		{
			name:       "недоступно только хранилище",
			storage:    storageErr,
			wantStatus: StatusDegraded,
			wantStates: []string{CheckOK, CheckFailed},
		},
		{
			name:       "обе зависимости недоступны",
			database:   databaseErr,
			storage:    storageErr,
			wantStatus: StatusDegraded,
			wantStates: []string{CheckFailed, CheckFailed},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := NewChecker(
				Check{Name: "database", Probe: probe(test.database)},
				Check{Name: "storage", Probe: probe(test.storage)},
			).Evaluate(context.Background())

			if report.Status != test.wantStatus {
				t.Fatalf("статус = %q, ожидался %q", report.Status, test.wantStatus)
			}
			if len(report.Checks) != 2 {
				t.Fatalf("получено %d проверок, ожидалось 2", len(report.Checks))
			}
			for i, want := range test.wantStates {
				if report.Checks[i].State != want {
					t.Fatalf("состояние проверки %q = %q, ожидалось %q", report.Checks[i].Name, report.Checks[i].State, want)
				}
			}
		})
	}
}

// TestEvaluateHonoursCancelledContext проверяет, что отмена HTTP-запроса
// доходит до каждой проверки, а не подменяется успехом или ожиданием.
func TestEvaluateHonoursCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	observed := 0
	checker := NewChecker(
		Check{Name: "database", Probe: func(probeCtx context.Context) error {
			observed++
			return probeCtx.Err()
		}},
		Check{Name: "storage", Probe: func(probeCtx context.Context) error {
			observed++
			return probeCtx.Err()
		}},
	)

	report := checker.Evaluate(ctx)
	if observed != 2 {
		t.Fatalf("отмена не передана в проверки: вызвано %d из 2", observed)
	}
	if report.Status != StatusDegraded {
		t.Fatalf("статус = %q, ожидался %q", report.Status, StatusDegraded)
	}
	for _, check := range report.Checks {
		if check.State != CheckFailed {
			t.Fatalf("проверка %q в состоянии %q, ожидалось %q", check.Name, check.State, CheckFailed)
		}
	}
}
