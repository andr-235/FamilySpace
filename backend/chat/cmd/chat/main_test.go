package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/chat/internal/health"
)

const testDatabaseDSN = "postgres://familyspace_chat:local-only-chat-password@postgres:5432/familyspace_chat?sslmode=disable"

func envGetter(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

func TestRunRequiresCommand(t *testing.T) {
	t.Parallel()

	if code := run(nil, envGetter(nil), &bytes.Buffer{}); code != 2 {
		t.Fatalf("код без подкоманды = %d, ожидался 2", code)
	}
	if code := run([]string{"unknown"}, envGetter(nil), &bytes.Buffer{}); code != 2 {
		t.Fatalf("код неизвестной подкоманды = %d, ожидался 2", code)
	}
}

func TestRunServeRejectsInvalidConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "без строки подключения",
			env:     map[string]string{},
			wantErr: "CHAT_DATABASE_DSN",
		},
		{
			name:    "чужая строка подключения не подходит",
			env:     map[string]string{"CORE_DATABASE_DSN": testDatabaseDSN},
			wantErr: "CHAT_DATABASE_DSN",
		},
		{
			name:    "некорректная строка подключения",
			env:     map[string]string{"CHAT_DATABASE_DSN": "mysql://user:local-only-chat-password@postgres:3306/familyspace_chat"},
			wantErr: "CHAT_DATABASE_DSN",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			if code := runServe(envGetter(test.env), &logs); code != 1 {
				t.Fatalf("код завершения = %d, ожидался 1", code)
			}

			record := singleLogRecord(t, logs.String())
			if level, _ := record["level"].(string); level != "ERROR" {
				t.Fatalf("уровень записи = %v, ожидался ERROR", record["level"])
			}
			message, _ := record["error"].(string)
			if !strings.Contains(message, test.wantErr) {
				t.Fatalf("ошибка %q не называет параметр %s", message, test.wantErr)
			}
			for _, secret := range []string{"local-only-chat-password", "postgres://", "mysql://"} {
				if strings.Contains(logs.String(), secret) {
					t.Fatalf("журнал раскрывает %q: %s", secret, logs.String())
				}
			}
		})
	}
}

// TestReadinessCheckerWithoutDatabase проверяет текущий контракт 6.1: проверка
// database объявлена, но не интегрирована, поэтому готовность не подтверждается.
func TestReadinessCheckerWithoutDatabase(t *testing.T) {
	t.Parallel()

	report := newReadinessChecker().Evaluate(context.Background())

	if report.Status != health.StatusDegraded {
		t.Fatalf("статус = %q, ожидался %q", report.Status, health.StatusDegraded)
	}
	if len(report.Checks) != 1 {
		t.Fatalf("получено %d проверок, ожидалась одна", len(report.Checks))
	}
	check := report.Checks[0]
	if check.Name != "database" || check.State != health.CheckNotIntegrated {
		t.Fatalf("проверка = %+v, ожидались database/not_integrated", check)
	}
}

// singleLogRecord проверяет, что вывод состоит ровно из одной JSON-записи.
func singleLogRecord(t *testing.T, output string) map[string]any {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 1 {
		t.Fatalf("ожидалась одна запись журнала, получено %d: %q", len(lines), output)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("запись журнала не является JSON: %v (%q)", err, lines[0])
	}
	return record
}
