package main

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	t.Parallel()

	full := config{
		Endpoint:  "http://storage:8333",
		Region:    "us-east-1",
		AccessKey: "access",
		SecretKey: "secret",
		Bucket:    "familyspace-media",
	}

	tests := []struct {
		name        string
		mutate      func(*config)
		wantErr     bool
		wantMissing []string
	}{
		{
			name:   "полная конфигурация",
			mutate: func(*config) {},
		},
		{
			name:        "отсутствует endpoint",
			mutate:      func(c *config) { c.Endpoint = "" },
			wantErr:     true,
			wantMissing: []string{"S3_ENDPOINT"},
		},
		{
			name:        "отсутствует бакет",
			mutate:      func(c *config) { c.Bucket = " " },
			wantErr:     true,
			wantMissing: []string{"S3_BUCKET"},
		},
		{
			name:        "отсутствуют ключи",
			mutate:      func(c *config) { c.AccessKey = ""; c.SecretKey = "" },
			wantErr:     true,
			wantMissing: []string{"S3_ACCESS_KEY", "S3_SECRET_KEY"},
		},
		{
			name:        "отсутствует регион и бакет",
			mutate:      func(c *config) { c.Region = ""; c.Bucket = "" },
			wantErr:     true,
			wantMissing: []string{"S3_REGION", "S3_BUCKET"},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg := full
			test.mutate(&cfg)

			err := cfg.validate()
			if !test.wantErr {
				if err != nil {
					t.Fatalf("validate() вернул ошибку: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("validate() не вернул ошибку для некорректной конфигурации")
			}
			for _, name := range test.wantMissing {
				if !strings.Contains(err.Error(), name) {
					t.Fatalf("ошибка %q не называет %s", err, name)
				}
			}
			if strings.Contains(err.Error(), full.SecretKey) {
				t.Fatalf("ошибка раскрывает секретное значение: %q", err)
			}
		})
	}
}

func TestLoadConfigFromEnvironment(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"S3_ENDPOINT":   " http://storage:8333 ",
		"S3_REGION":     "us-east-1",
		"S3_ACCESS_KEY": "access",
		"S3_SECRET_KEY": "secret",
		"S3_BUCKET":     "familyspace-media",
	}

	cfg := loadConfig(func(key string) string { return env[key] })

	if cfg.Endpoint != "http://storage:8333" {
		t.Fatalf("endpoint не нормализован: %q", cfg.Endpoint)
	}
	if cfg.Bucket != "familyspace-media" {
		t.Fatalf("бакет прочитан неверно: %q", cfg.Bucket)
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate() вернул ошибку для полного окружения: %v", err)
	}
}
