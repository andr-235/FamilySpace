package config

import (
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Parallel()

	const (
		validDSN = "postgres://familyspace_chat:local-only-test-password@postgres:5432/familyspace_chat?sslmode=disable"
		// secretMarker встречается только в некорректных строках подключения:
		// ошибка не должна раскрывать значения параметров.
		secretMarker = "local-only-secret"
	)

	tests := []struct {
		name      string
		env       map[string]string
		wantErr   bool
		wantInErr string
		wantDSN   string
	}{
		{
			name:    "полная конфигурация",
			env:     map[string]string{"CHAT_DATABASE_DSN": validDSN},
			wantDSN: validDSN,
		},
		{
			name:    "значение нормализуется по краям",
			env:     map[string]string{"CHAT_DATABASE_DSN": "  " + validDSN + "  "},
			wantDSN: validDSN,
		},
		{
			name:      "отсутствует строка подключения",
			env:       map[string]string{},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
		{
			name:      "пустая строка подключения",
			env:       map[string]string{"CHAT_DATABASE_DSN": "   "},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
		{
			name:      "неподдерживаемая схема",
			env:       map[string]string{"CHAT_DATABASE_DSN": "mysql://user:" + secretMarker + "@postgres:3306/familyspace_chat"},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
		{
			name:      "без хоста",
			env:       map[string]string{"CHAT_DATABASE_DSN": "postgres://user:" + secretMarker + "@:5432/familyspace_chat"},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
		{
			name:      "без имени базы",
			env:       map[string]string{"CHAT_DATABASE_DSN": "postgres://user:" + secretMarker + "@postgres:5432"},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
		{
			name:      "строка не является URL",
			env:       map[string]string{"CHAT_DATABASE_DSN": "postgres://user:" + secretMarker + "@postgres:5432/%zz"},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
		{
			// Конфигурация Chat не должна принимать DSN Core API вместо своей базы.
			name:      "передан параметр Core API вместо DSN Chat",
			env:       map[string]string{"CORE_DATABASE_DSN": validDSN},
			wantErr:   true,
			wantInErr: "CHAT_DATABASE_DSN",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := Load(func(key string) string { return test.env[key] })

			if !test.wantErr {
				if err != nil {
					t.Fatalf("Load() вернул ошибку для корректной конфигурации: %v", err)
				}
				if cfg.DatabaseDSN != test.wantDSN {
					t.Fatalf("DSN прочитан неверно: %q", cfg.DatabaseDSN)
				}
				return
			}

			if err == nil {
				t.Fatal("Load() не вернул ошибку для некорректной конфигурации")
			}
			if !strings.Contains(err.Error(), test.wantInErr) {
				t.Fatalf("ошибка %q не называет параметр %s", err, test.wantInErr)
			}
			for _, secret := range []string{secretMarker, validDSN} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("ошибка раскрывает значение параметра: %q", err)
				}
			}
		})
	}
}
