package health

import (
	"context"
	"errors"
	"testing"
)

func TestEvaluate(t *testing.T) {
	t.Parallel()

	passing := Check{Name: "database", Probe: func(context.Context) error { return nil }}
	failing := Check{
		Name: "storage",
		Probe: func(context.Context) error {
			return errors.New("бакет недоступен")
		},
	}

	tests := []struct {
		name       string
		checker    *Checker
		wantStatus string
		wantOK     bool
		wantNames  []string
		wantDetail string
	}{
		{
			name:       "проверки не объявлены",
			checker:    NewChecker(),
			wantStatus: StatusOK,
			wantOK:     true,
		},
		{
			name:       "все проверки пройдены",
			checker:    NewChecker(passing),
			wantStatus: StatusOK,
			wantOK:     true,
			wantNames:  []string{"database"},
		},
		{
			name:       "одна проверка не пройдена",
			checker:    NewChecker(passing, failing),
			wantStatus: StatusDegraded,
			wantNames:  []string{"database", "storage"},
			wantDetail: "бакет недоступен",
		},
		{
			name:       "объявленная проверка без реализации",
			checker:    NewChecker(Pending("storage")),
			wantStatus: StatusDegraded,
			wantNames:  []string{"storage"},
			wantDetail: ErrNotImplemented.Error(),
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
			if report.OK() != test.wantOK {
				t.Fatalf("OK() = %v, ожидалось %v", report.OK(), test.wantOK)
			}
			if len(report.Checks) != len(test.wantNames) {
				t.Fatalf("получено %d проверок, ожидалось %d", len(report.Checks), len(test.wantNames))
			}
			for i, name := range test.wantNames {
				if report.Checks[i].Name != name {
					t.Fatalf("проверка %d = %q, ожидалась %q", i, report.Checks[i].Name, name)
				}
			}
			if test.wantDetail != "" && report.Checks[len(report.Checks)-1].Detail != test.wantDetail {
				t.Fatalf("detail = %q, ожидался %q", report.Checks[len(report.Checks)-1].Detail, test.wantDetail)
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
