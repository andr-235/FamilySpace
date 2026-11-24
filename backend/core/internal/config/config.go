// Package config читает конфигурацию Core API из переменных окружения и
// проверяет её до старта сервиса.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	// InternalSecretMinLength и InternalSecretMaxLength ограничивают длину
	// сервисного секрета внутреннего маршрута. Короткое значение не даёт
	// достаточной энтропии, чрезмерное не нужно и усложняет диагностику.
	InternalSecretMinLength = 32
	InternalSecretMaxLength = 512
)

// Config содержит проверенные параметры сервиса.
type Config struct {
	// DatabaseDSN — строка подключения к базе Core API. Значение проверяется
	// при старте и передаётся в пул соединений; сам пул открывается в сервисе.
	DatabaseDSN string
	// SetupDevOrigins — явно разрешённые точки входа dev-профиля Vite для
	// маршрутов настройки. Пустой список означает, что allowlist содержит
	// только production-адреса.
	SetupDevOrigins []string
	// InternalSecret — сервисный секрет внутреннего маршрута Chat → Core.
	// Подкоманда migrate его не использует, поэтому обязательность проверяется
	// только при запуске serve.
	InternalSecret string
}

// Load читает параметры через getenv и проверяет их.
func Load(getenv func(string) string) (Config, error) {
	devOrigins, err := parseSetupDevOrigins(getenv("CORE_SETUP_DEV_ORIGIN"))
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		DatabaseDSN:     strings.TrimSpace(getenv("CORE_DATABASE_DSN")),
		SetupDevOrigins: devOrigins,
		InternalSecret:  strings.TrimSpace(getenv("SERVICE_INTERNAL_SECRET")),
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// ValidateInternalSecret проверяет сервисный секрет перед запуском serve.
// Пустое или слишком короткое значение не допускает старт с незащищённым
// внутренним маршрутом; ошибка называет параметр, но не его значение.
func (c Config) ValidateInternalSecret() error {
	switch {
	case c.InternalSecret == "":
		return errors.New("не задан обязательный параметр SERVICE_INTERNAL_SECRET")
	case len(c.InternalSecret) < InternalSecretMinLength:
		return fmt.Errorf("SERVICE_INTERNAL_SECRET короче %d байт", InternalSecretMinLength)
	case len(c.InternalSecret) > InternalSecretMaxLength:
		return fmt.Errorf("SERVICE_INTERNAL_SECRET длиннее %d байт", InternalSecretMaxLength)
	default:
		return nil
	}
}

// validate называет параметр, но не раскрывает его значение.
func (c Config) validate() error {
	if c.DatabaseDSN == "" {
		return errors.New("не задан обязательный параметр CORE_DATABASE_DSN")
	}
	if err := validateDSN(c.DatabaseDSN); err != nil {
		return fmt.Errorf("некорректное значение CORE_DATABASE_DSN: %w", err)
	}
	return nil
}

// validateDSN проверяет только те части строки подключения, которые известны
// без обращения к базе данных.
func validateDSN(dsn string) error {
	parsed, err := url.Parse(dsn)
	if err != nil {
		// Ошибка url.Parse содержит исходную строку, поэтому она не возвращается.
		return errors.New("строка подключения не является URL")
	}
	switch parsed.Scheme {
	case "postgres", "postgresql":
	default:
		return errors.New("схема должна быть postgres или postgresql")
	}
	if parsed.Hostname() == "" {
		return errors.New("не указан хост базы данных")
	}
	if strings.Trim(parsed.Path, "/") == "" {
		return errors.New("не указано имя базы данных")
	}
	return nil
}

// parseSetupDevOrigins читает необязательный список dev-точек входа через
// запятую. Допускаются только локальные origin с явным портом: production
// allowlist не расширяется автоматически, а внешний адрес в этой переменной
// был бы обходом ограничения.
func parseSetupDevOrigins(value string) ([]string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, nil
	}

	origins := make([]string, 0, 2)
	for _, item := range strings.Split(trimmed, ",") {
		origin := strings.TrimSpace(item)
		if origin == "" {
			continue
		}
		parsed, err := url.Parse(origin)
		if err != nil {
			return nil, errors.New("CORE_SETUP_DEV_ORIGIN содержит некорректный origin")
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return nil, errors.New("CORE_SETUP_DEV_ORIGIN должен использовать http или https")
		}
		if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
			(parsed.Path != "" && parsed.Path != "/") {
			return nil, errors.New("CORE_SETUP_DEV_ORIGIN должен содержать только схему, хост и порт")
		}
		if parsed.Port() == "" {
			return nil, errors.New("CORE_SETUP_DEV_ORIGIN должен указывать порт")
		}
		if !isLoopbackHost(parsed.Hostname()) {
			return nil, errors.New("CORE_SETUP_DEV_ORIGIN должен указывать на loopback-хост")
		}
		origins = append(origins, strings.ToLower(parsed.Scheme+"://"+parsed.Host))
	}
	return origins, nil
}

func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}
