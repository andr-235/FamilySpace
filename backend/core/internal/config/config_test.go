package config

import (
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Parallel()

	const (
		validDSN = "postgres://familyspace_core:local-only-test-password@postgres:5432/familyspace?sslmode=disable"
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
			env:     map[string]string{"CORE_DATABASE_DSN": validDSN},
			wantDSN: validDSN,
		},
		{
			name:    "значение нормализуется по краям",
			env:     map[string]string{"CORE_DATABASE_DSN": "  " + validDSN + "  "},
			wantDSN: validDSN,
		},
		{
			name:      "отсутствует строка подключения",
			env:       map[string]string{},
			wantErr:   true,
			wantInErr: "CORE_DATABASE_DSN",
		},
		{
			name:      "пустая строка подключения",
			env:       map[string]string{"CORE_DATABASE_DSN": "   "},
			wantErr:   true,
			wantInErr: "CORE_DATABASE_DSN",
		},
		{
			name:      "неподдерживаемая схема",
			env:       map[string]string{"CORE_DATABASE_DSN": "mysql://user:" + secretMarker + "@postgres:3306/familyspace"},
			wantErr:   true,
			wantInErr: "CORE_DATABASE_DSN",
		},
		{
			name:      "без хоста",
			env:       map[string]string{"CORE_DATABASE_DSN": "postgres://user:" + secretMarker + "@:5432/familyspace"},
			wantErr:   true,
			wantInErr: "CORE_DATABASE_DSN",
		},
		{
			name:      "без имени базы",
			env:       map[string]string{"CORE_DATABASE_DSN": "postgres://user:" + secretMarker + "@postgres:5432"},
			wantErr:   true,
			wantInErr: "CORE_DATABASE_DSN",
		},
		{
			name:      "строка не является URL",
			env:       map[string]string{"CORE_DATABASE_DSN": "postgres://user:" + secretMarker + "@postgres:5432/%zz"},
			wantErr:   true,
			wantInErr: "CORE_DATABASE_DSN",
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

func TestLoadSetupDevOrigin(t *testing.T) {
	t.Parallel()

	const validDSN = "postgres://familyspace_core:local-only-test-password@postgres:5432/familyspace"

	tests := []struct {
		name      string
		value     string
		want      []string
		wantErr   bool
		wantInErr string
	}{
		{name: "не задан"},
		{name: "пустой", value: "   "},
		{name: "один адрес", value: "http://127.0.0.1:5173", want: []string{"http://127.0.0.1:5173"}},
		{name: "два адреса", value: " http://127.0.0.1:5173 , http://localhost:5173 ",
			want: []string{"http://127.0.0.1:5173", "http://localhost:5173"}},
		{name: "без порта", value: "http://127.0.0.1", wantErr: true, wantInErr: "CORE_SETUP_DEV_ORIGIN"},
		{name: "внешний хост", value: "http://192.168.1.10:5173", wantErr: true, wantInErr: "CORE_SETUP_DEV_ORIGIN"},
		{name: "чужой домен", value: "http://example.com:5173", wantErr: true, wantInErr: "CORE_SETUP_DEV_ORIGIN"},
		{name: "с путём", value: "http://127.0.0.1:5173/app", wantErr: true, wantInErr: "CORE_SETUP_DEV_ORIGIN"},
		{name: "с учётными данными", value: "http://user:pass@127.0.0.1:5173", wantErr: true, wantInErr: "CORE_SETUP_DEV_ORIGIN"},
		{name: "другая схема", value: "ftp://127.0.0.1:5173", wantErr: true, wantInErr: "CORE_SETUP_DEV_ORIGIN"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := Load(func(key string) string {
				switch key {
				case "CORE_DATABASE_DSN":
					return validDSN
				case "CORE_SETUP_DEV_ORIGIN":
					return test.value
				default:
					return ""
				}
			})
			if test.wantErr {
				if err == nil {
					t.Fatal("Load() принял недопустимый CORE_SETUP_DEV_ORIGIN")
				}
				if !strings.Contains(err.Error(), test.wantInErr) {
					t.Fatalf("ошибка %q не называет параметр %s", err, test.wantInErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() вернул ошибку: %v", err)
			}
			if len(cfg.SetupDevOrigins) != len(test.want) {
				t.Fatalf("dev-origins = %v, ожидались %v", cfg.SetupDevOrigins, test.want)
			}
			for index := range test.want {
				if cfg.SetupDevOrigins[index] != test.want[index] {
					t.Fatalf("dev-origins = %v, ожидались %v", cfg.SetupDevOrigins, test.want)
				}
			}
		})
	}
}

func TestValidateInternalSecret(t *testing.T) {
	t.Parallel()

	const secretMarker = "local-only-internal-secret-marker"

	tests := []struct {
		name      string
		secret    string
		wantErr   bool
		wantInErr string
	}{
		{name: "не задан", wantErr: true, wantInErr: "SERVICE_INTERNAL_SECRET"},
		{name: "короче минимума", secret: strings.Repeat("a", InternalSecretMinLength-1),
			wantErr: true, wantInErr: "SERVICE_INTERNAL_SECRET"},
		{name: "минимальная длина", secret: strings.Repeat("a", InternalSecretMinLength)},
		{name: "длиннее максимума", secret: strings.Repeat("a", InternalSecretMaxLength+1),
			wantErr: true, wantInErr: "SERVICE_INTERNAL_SECRET"},
		{name: "маркер не раскрывается", secret: secretMarker},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := (Config{InternalSecret: test.secret}).ValidateInternalSecret()
			if test.wantErr {
				if err == nil {
					t.Fatal("ValidateInternalSecret() принял недопустимый секрет")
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
				t.Fatalf("ValidateInternalSecret() вернул ошибку: %v", err)
			}
		})
	}
}
