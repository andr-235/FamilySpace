package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

func TestRunMigrateConfigAndFlags(t *testing.T) {
	t.Parallel()

	migrationsDir := t.TempDir()
	missingDir := filepath.Join(t.TempDir(), "missing")

	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		wantCode int
		wantIn   string
	}{
		{
			name:     "без строки подключения",
			args:     []string{"migrate", "--dir", migrationsDir},
			env:      map[string]string{},
			wantCode: 1,
			wantIn:   "CHAT_DATABASE_DSN",
		},
		{
			name:     "чужая строка подключения не подходит",
			args:     []string{"migrate", "--dir", migrationsDir},
			env:      map[string]string{"CORE_DATABASE_DSN": testDatabaseDSN},
			wantCode: 1,
			wantIn:   "CHAT_DATABASE_DSN",
		},
		{
			name:     "недопустимый таймаут блокировки",
			args:     []string{"migrate", "--dir", migrationsDir, "--lock-timeout", "0s"},
			env:      map[string]string{"CHAT_DATABASE_DSN": testDatabaseDSN},
			wantCode: 1,
			wantIn:   "--lock-timeout",
		},
		{
			name:     "нечисловой таймаут блокировки",
			args:     []string{"migrate", "--lock-timeout", "soon"},
			env:      map[string]string{"CHAT_DATABASE_DSN": testDatabaseDSN},
			wantCode: 2,
		},
		{
			name:     "неизвестный флаг",
			args:     []string{"migrate", "--unknown"},
			env:      map[string]string{"CHAT_DATABASE_DSN": testDatabaseDSN},
			wantCode: 2,
		},
		{
			name:     "отсутствующий каталог миграций",
			args:     []string{"migrate", "--dir", missingDir},
			env:      map[string]string{"CHAT_DATABASE_DSN": testDatabaseDSN},
			wantCode: 1,
			wantIn:   missingDir,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			code := run(test.args, envGetter(test.env), &logs)
			if code != test.wantCode {
				t.Fatalf("код завершения = %d, ожидался %d (%s)", code, test.wantCode, logs.String())
			}
			if test.wantIn != "" && !strings.Contains(logText(t, logs.String()), test.wantIn) {
				t.Fatalf("вывод не содержит %q: %s", test.wantIn, logs.String())
			}
			for _, secret := range []string{"local-only-chat-password", "postgres://"} {
				if strings.Contains(logs.String(), secret) {
					t.Fatalf("вывод раскрывает %q: %s", secret, logs.String())
				}
			}
		})
	}
}

// TestReadinessCheckerUsesRealProbe проверяет, что производственная сборка
// использует реальную проверку database и не возвращает not_integrated.
func TestReadinessCheckerUsesRealProbe(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		probe      func(context.Context) error
		wantStatus string
		wantState  string
	}{
		{
			name:       "база доступна",
			probe:      func(context.Context) error { return nil },
			wantStatus: health.StatusOK,
			wantState:  health.CheckOK,
		},
		{
			name:       "база недоступна",
			probe:      func(context.Context) error { return errors.New("PostgreSQL недоступен") },
			wantStatus: health.StatusDegraded,
			wantState:  health.CheckFailed,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := newReadinessChecker(test.probe).Evaluate(context.Background())

			if report.Status != test.wantStatus {
				t.Fatalf("статус = %q, ожидался %q", report.Status, test.wantStatus)
			}
			if len(report.Checks) != 1 {
				t.Fatalf("получено %d проверок, ожидалась одна", len(report.Checks))
			}
			check := report.Checks[0]
			if check.Name != "database" || check.State != test.wantState {
				t.Fatalf("проверка = %+v, ожидались database/%s", check, test.wantState)
			}
			if check.State == health.CheckNotIntegrated {
				t.Fatal("производственная проверка осталась not_integrated")
			}
		})
	}
}

// TestRunHealthcheck проверяет контракт подкоманды: код 0 только при ответе
// 200, ненулевой код при отказе, недоступном сервере и некорректных
// аргументах. Строка подключения к базе не требуется: проверяется работающий
// HTTP-сервер.
func TestRunHealthcheck(t *testing.T) {
	t.Parallel()

	t.Run("успешная проверка без CHAT_DATABASE_DSN", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		var output bytes.Buffer
		if code := run([]string{"healthcheck", "--url", server.URL + "/readyz"}, envGetter(nil), &output); code != 0 {
			t.Fatalf("код завершения = %d, ожидался 0 (%s)", code, output.String())
		}
		if output.Len() != 0 {
			t.Fatalf("успешная проверка что-то вывела: %q", output.String())
		}
	})

	t.Run("отказ сервиса", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		var output bytes.Buffer
		if code := run([]string{"healthcheck", "--url", server.URL}, envGetter(nil), &output); code != 1 {
			t.Fatalf("код завершения = %d, ожидался 1", code)
		}
		if !strings.Contains(output.String(), "503") {
			t.Fatalf("вывод не называет код ответа: %q", output.String())
		}
	})

	t.Run("недоступный сервер", func(t *testing.T) {
		t.Parallel()

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("не удалось получить свободный порт: %v", err)
		}
		addr := listener.Addr().String()
		listener.Close()

		var output bytes.Buffer
		if code := run([]string{"healthcheck", "--url", "http://" + addr + "/readyz"}, envGetter(nil), &output); code != 1 {
			t.Fatalf("код завершения = %d, ожидался 1", code)
		}
	})

	t.Run("некорректные аргументы", func(t *testing.T) {
		t.Parallel()

		var output bytes.Buffer
		if code := run([]string{"healthcheck", "--unknown"}, envGetter(nil), &output); code != 2 {
			t.Fatalf("код завершения = %d, ожидался 2", code)
		}
	})

	t.Run("некорректный адрес", func(t *testing.T) {
		t.Parallel()

		var output bytes.Buffer
		if code := run([]string{"healthcheck", "--url", "://bad"}, envGetter(nil), &output); code != 1 {
			t.Fatalf("код завершения = %d, ожидался 1", code)
		}
	})

	t.Run("вывод без секретов", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		var output bytes.Buffer
		run([]string{"healthcheck", "--url", server.URL}, envGetter(map[string]string{
			"CHAT_DATABASE_DSN": testDatabaseDSN,
		}), &output)
		for _, secret := range []string{"local-only-chat-password", "postgres://", "CHAT_DATABASE_DSN"} {
			if strings.Contains(output.String(), secret) {
				t.Fatalf("вывод раскрывает %q: %s", secret, output.String())
			}
		}
	})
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

// logText объединяет сырой вывод с раскодированными полями JSON-записей: пути
// внутри JSON экранированы, поэтому проверка по сырому тексту ненадёжна.
func logText(t *testing.T, output string) string {
	t.Helper()

	parts := []string{output}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		for _, field := range []string{"msg", "error"} {
			if text, _ := record[field].(string); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, " ")
}
