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

func TestValidateService(t *testing.T) {
	t.Parallel()

	const secretMarker = "local-only-internal-marker"

	tests := []struct {
		name      string
		coreURL   string
		secret    string
		wantErr   bool
		wantInErr string
	}{
		{name: "корректная конфигурация", coreURL: "http://core-api:8080",
			secret: strings.Repeat("s", InternalSecretMinLength)},
		{name: "core URL с завершающим слешем", coreURL: "http://core-api:8080/",
			secret: strings.Repeat("s", InternalSecretMinLength)},
		{name: "нет адреса Core", secret: strings.Repeat("s", InternalSecretMinLength),
			wantErr: true, wantInErr: CoreAPIParameter},
		{name: "относительный адрес", coreURL: "/core", secret: strings.Repeat("s", InternalSecretMinLength),
			wantErr: true, wantInErr: CoreAPIParameter},
		{name: "неподдерживаемая схема", coreURL: "ftp://core-api:8080",
			secret: strings.Repeat("s", InternalSecretMinLength), wantErr: true, wantInErr: CoreAPIParameter},
		{name: "адрес с путём", coreURL: "http://core-api:8080/api",
			secret: strings.Repeat("s", InternalSecretMinLength), wantErr: true, wantInErr: CoreAPIParameter},
		{name: "адрес с учётными данными", coreURL: "http://user:pass@core-api:8080",
			secret: strings.Repeat("s", InternalSecretMinLength), wantErr: true, wantInErr: CoreAPIParameter},
		{name: "нет секрета", coreURL: "http://core-api:8080",
			wantErr: true, wantInErr: InternalSecretParameter},
		{name: "короткий секрет", coreURL: "http://core-api:8080",
			secret: "short", wantErr: true, wantInErr: InternalSecretParameter},
		{name: "маркер не раскрывается", coreURL: "http://core-api:8080",
			secret: secretMarker, wantErr: true, wantInErr: InternalSecretParameter},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := (Config{CoreAPIURL: test.coreURL, InternalSecret: test.secret}).ValidateService()
			if test.wantErr {
				if err == nil {
					t.Fatal("ValidateService() принял недопустимую конфигурацию")
				}
				if !strings.Contains(err.Error(), test.wantInErr) {
					t.Fatalf("ошибка %q не называет параметр %s", err, test.wantInErr)
				}
				if strings.Contains(err.Error(), secretMarker) {
					t.Fatalf("ошибка раскрывает значение секрета: %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateService() вернул ошибку: %v", err)
			}
		})
	}
}
