package health

import (
	"context"
	"errors"
	"testing"
)

func TestEvaluate(t *testing.T) {
	t.Parallel()

	passingDatabase := Check{Name: "database", Probe: func(context.Context) error { return nil }}
	failingDatabase := Check{
		Name: "database",
		Probe: func(context.Context) error {
			return errors.New("PostgreSQL недоступен")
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
			name:       "проверка интегрирована и пройдена",
			checker:    NewChecker(passingDatabase),
			wantStatus: StatusOK,
			wantStates: []string{CheckOK},
		},
		{
			name:        "интегрированная проверка не пройдена",
			checker:     NewChecker(failingDatabase),
			wantStatus:  StatusDegraded,
			wantStates:  []string{CheckFailed},
			wantDetails: []string{"PostgreSQL недоступен"},
		},
		{
			name:        "проверка не интегрирована",
			checker:     NewChecker(Pending("database")),
			wantStatus:  StatusDegraded,
			wantStates:  []string{CheckNotIntegrated},
			wantDetails: []string{"проверка не интегрирована в этой сборке"},
		},
		{
			name:       "неинтегрированная проверка не мешает пройденной",
			checker:    NewChecker(passingDatabase, Pending("storage")),
			wantStatus: StatusOK,
			wantStates: []string{CheckOK, CheckNotIntegrated},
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

// TestEvaluateHonoursCancelledContext проверяет, что отмена HTTP-запроса
// доходит до проверки, а не подменяется успехом или ожиданием.
func TestEvaluateHonoursCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	observed := 0
	checker := NewChecker(Check{Name: "database", Probe: func(probeCtx context.Context) error {
		observed++
		return probeCtx.Err()
	}})

	report := checker.Evaluate(ctx)
	if observed != 1 {
		t.Fatalf("отмена не передана в проверку: вызвано %d из 1", observed)
	}
	if report.Status != StatusDegraded {
		t.Fatalf("статус = %q, ожидался %q", report.Status, StatusDegraded)
	}
	if report.Checks[0].State != CheckFailed {
		t.Fatalf("проверка в состоянии %q, ожидалось %q", report.Checks[0].State, CheckFailed)
	}
}
