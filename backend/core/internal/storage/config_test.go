package storage

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const (
	testAccessKey = "local-only-test-access-key"
	testSecretKey = "local-only-test-secret-key"
)

func fullEnv() map[string]string {
	return map[string]string{
		"S3_ENDPOINT":   "http://storage:8333",
		"S3_REGION":     "us-east-1",
		"S3_ACCESS_KEY": testAccessKey,
		"S3_SECRET_KEY": testSecretKey,
		"S3_BUCKET":     "familyspace-media",
	}
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()

	want := Config{
		Endpoint:  "http://storage:8333",
		Region:    "us-east-1",
		AccessKey: testAccessKey,
		SecretKey: testSecretKey,
		Bucket:    "familyspace-media",
	}

	tests := []struct {
		name      string
		env       map[string]string
		want      Config
		wantInErr string
	}{
		{name: "полная конфигурация", env: fullEnv(), want: want},
		{
			name: "значения нормализуются по краям",
			env: map[string]string{
				"S3_ENDPOINT":   "  http://storage:8333  ",
				"S3_REGION":     " us-east-1 ",
				"S3_ACCESS_KEY": testAccessKey,
				"S3_SECRET_KEY": testSecretKey,
				"S3_BUCKET":     " familyspace-media ",
			},
			want: want,
		},
		{
			name:      "endpoint без схемы",
			env:       withEnv(fullEnv(), "S3_ENDPOINT", "storage:8333"),
			wantInErr: "S3_ENDPOINT",
		},
		{
			name:      "endpoint с неподдерживаемой схемой",
			env:       withEnv(fullEnv(), "S3_ENDPOINT", "ftp://storage:8333"),
			wantInErr: "S3_ENDPOINT",
		},
		{
			name:      "endpoint без хоста",
			env:       withEnv(fullEnv(), "S3_ENDPOINT", "http://"),
			wantInErr: "S3_ENDPOINT",
		},
		{
			name:      "endpoint с учётными данными",
			env:       withEnv(fullEnv(), "S3_ENDPOINT", "http://"+testAccessKey+":"+testSecretKey+"@storage:8333"),
			wantInErr: "S3_ENDPOINT",
		},
		{
			name:      "endpoint с параметрами запроса",
			env:       withEnv(fullEnv(), "S3_ENDPOINT", "http://storage:8333/?key="+testSecretKey),
			wantInErr: "S3_ENDPOINT",
		},
		{
			name:      "endpoint не является URL",
			env:       withEnv(fullEnv(), "S3_ENDPOINT", "http://storage:8333/%zz?secret="+testSecretKey),
			wantInErr: "S3_ENDPOINT",
		},
	}

	// Каждый обязательный параметр проверяется отдельно: ошибка должна
	// называть именно его.
	for _, name := range []string{"S3_ENDPOINT", "S3_REGION", "S3_ACCESS_KEY", "S3_SECRET_KEY", "S3_BUCKET"} {
		env := fullEnv()
		delete(env, name)
		tests = append(tests, struct {
			name      string
			env       map[string]string
			want      Config
			wantInErr string
		}{name: "отсутствует " + name, env: env, wantInErr: name})
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := LoadConfig(func(key string) string { return test.env[key] })
			if test.wantInErr == "" {
				if err != nil {
					t.Fatalf("LoadConfig() вернул ошибку для корректной конфигурации: %v", err)
				}
				if cfg != test.want {
					t.Fatalf("конфигурация прочитана неверно: %#v", cfg)
				}
				return
			}

			if err == nil {
				t.Fatal("LoadConfig() не вернул ошибку для некорректной конфигурации")
			}
			if !strings.Contains(err.Error(), test.wantInErr) {
				t.Fatalf("ошибка %q не называет параметр %s", err, test.wantInErr)
			}
			for _, secret := range []string{testAccessKey, testSecretKey, "storage:8333"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("ошибка раскрывает значение параметра: %q", err)
				}
			}
		})
	}
}

// withEnv возвращает копию окружения с подменённым значением параметра.
func withEnv(env map[string]string, key, value string) map[string]string {
	copied := make(map[string]string, len(env))
	for name, current := range env {
		copied[name] = current
	}
	copied[key] = value
	return copied
}

// TestConfigDoesNotRevealSecrets проверяет, что конфигурация целиком не
// выводит ключи доступа ни через форматирование, ни через slog.
func TestConfigDoesNotRevealSecrets(t *testing.T) {
	t.Parallel()

	cfg := Config{
		Endpoint:  "http://storage:8333",
		Region:    "us-east-1",
		AccessKey: testAccessKey,
		SecretKey: testSecretKey,
		Bucket:    "familyspace-media",
	}

	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		rendered := fmt.Sprintf(format, cfg)
		for _, secret := range []string{testAccessKey, testSecretKey} {
			if strings.Contains(rendered, secret) {
				t.Fatalf("формат %s раскрывает секрет: %q", format, rendered)
			}
		}
		if format != "%s" && !strings.Contains(rendered, cfg.Endpoint) {
			t.Fatalf("формат %s потерял безопасные поля: %q", format, rendered)
		}
	}

	var buffer bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buffer, nil))
	logger.Info("конфигурация хранилища", "config", cfg)
	logger.Info("конфигурация хранилища", slog.Any("storage", cfg))
	logger.Info("конфигурация хранилища", slog.Group("storage_config", "endpoint", cfg.Endpoint, "region", cfg.Region))

	logged := buffer.String()
	for _, secret := range []string{testAccessKey, testSecretKey} {
		if strings.Contains(logged, secret) {
			t.Fatalf("журнал раскрывает секрет: %q", logged)
		}
	}
	if !strings.Contains(logged, "http://storage:8333") {
		t.Fatalf("журнал не содержит ожидаемых безопасных полей: %q", logged)
	}
}
