// Package storage настраивает S3-клиент Core API и проверяет доступность
// бакета через стандартный S3 API (ADR 0004).
package storage

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

// redacted заменяет секретные значения в любом выводе конфигурации.
const redacted = "[скрыто]"

// Config — проверенные параметры S3-совместимого хранилища. Значения
// приходят только из окружения: ключи доступа в коде и файлах репозитория
// не хранятся.
type Config struct {
	Endpoint  string
	Region    string
	AccessKey string
	SecretKey string
	Bucket    string
}

// LoadConfig читает параметры через getenv и проверяет их. Все пять
// переменных обязательны; подключение чтения к запуску сервиса выполняется
// задачей 5.2 вместе с проверкой готовности.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		Endpoint:  strings.TrimSpace(getenv("S3_ENDPOINT")),
		Region:    strings.TrimSpace(getenv("S3_REGION")),
		AccessKey: getenv("S3_ACCESS_KEY"),
		SecretKey: getenv("S3_SECRET_KEY"),
		Bucket:    strings.TrimSpace(getenv("S3_BUCKET")),
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// validate называет параметры и причину отказа, но не раскрывает значения.
func (c Config) validate() error {
	missing := make([]string, 0, 5)
	for _, field := range []struct {
		name  string
		value string
	}{
		{"S3_ENDPOINT", c.Endpoint},
		{"S3_REGION", c.Region},
		{"S3_ACCESS_KEY", c.AccessKey},
		{"S3_SECRET_KEY", c.SecretKey},
		{"S3_BUCKET", c.Bucket},
	} {
		if strings.TrimSpace(field.value) == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("не заданы обязательные переменные окружения: %s", strings.Join(missing, ", "))
	}
	if err := validateEndpoint(c.Endpoint); err != nil {
		return fmt.Errorf("некорректное значение S3_ENDPOINT: %w", err)
	}
	return nil
}

// validateEndpoint проверяет только формат адреса: доступность проверяется
// сетевым вызовом, а не разбором строки.
func validateEndpoint(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		// Ошибка url.Parse содержит исходную строку, поэтому она не возвращается.
		return errors.New("адрес не является URL")
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return errors.New("схема должна быть http или https")
	}
	if parsed.Hostname() == "" {
		return errors.New("не указан хост")
	}
	if parsed.User != nil {
		return errors.New("адрес не должен содержать учётные данные")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("адрес не должен содержать параметры запроса или фрагмент")
	}
	return nil
}

// String скрывает ключи доступа: конфигурация может попасть в журнал через
// %v или %+v и не должна раскрывать секреты.
func (c Config) String() string {
	return fmt.Sprintf("storage.Config{Endpoint:%q, Region:%q, AccessKey:%q, SecretKey:%q, Bucket:%q}",
		c.Endpoint, c.Region, redacted, redacted, c.Bucket)
}

// GoString скрывает ключи доступа при выводе через %#v.
func (c Config) GoString() string {
	return c.String()
}

// LogValue скрывает ключи доступа при передаче конфигурации в slog.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("endpoint", c.Endpoint),
		slog.String("region", c.Region),
		slog.String("access_key", redacted),
		slog.String("secret_key", redacted),
		slog.String("bucket", c.Bucket),
	)
}
