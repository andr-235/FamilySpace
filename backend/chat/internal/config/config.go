// Package config читает конфигурацию Chat из переменных окружения и проверяет
// её до старта сервиса.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Config содержит проверенные параметры сервиса.
type Config struct {
	// DatabaseDSN — строка подключения к собственной базе Chat. Значение
	// проверяется при старте и передаётся в пул соединений; сам пул открывается
	// в сервисе.
	DatabaseDSN string
	// CoreAPIURL — внутренний адрес Core API в сети Compose. Подкоманда
	// migrate его не использует.
	CoreAPIURL string
	// InternalSecret — сервисный секрет внутреннего маршрута проверки сессии.
	// Обязателен только для serve: migrate работает без него.
	InternalSecret string
}

const (
	// CoreAPIParameter и InternalSecretParameter — имена параметров для
	// сообщений об ошибке; значения в текст не попадают.
	CoreAPIParameter        = "CORE_API_URL"
	InternalSecretParameter = "SERVICE_INTERNAL_SECRET"

	// InternalSecretMinLength и InternalSecretMaxLength совпадают с
	// ограничениями Core API: короткий секрет не даёт достаточной энтропии.
	InternalSecretMinLength = 32
	InternalSecretMaxLength = 512
)

// Load читает параметры через getenv и проверяет их.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseDSN:    strings.TrimSpace(getenv("CHAT_DATABASE_DSN")),
		CoreAPIURL:     strings.TrimSpace(getenv(CoreAPIParameter)),
		InternalSecret: strings.TrimSpace(getenv(InternalSecretParameter)),
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// ValidateService проверяет параметры подкоманды serve: адрес Core API и
// сервисный секрет. Ошибка называет параметр, но не его значение.
func (c Config) ValidateService() error {
	if err := validateCoreAPIURL(c.CoreAPIURL); err != nil {
		return err
	}
	switch {
	case c.InternalSecret == "":
		return fmt.Errorf("не задан обязательный параметр %s", InternalSecretParameter)
	case len(c.InternalSecret) < InternalSecretMinLength:
		return fmt.Errorf("%s короче %d байт", InternalSecretParameter, InternalSecretMinLength)
	case len(c.InternalSecret) > InternalSecretMaxLength:
		return fmt.Errorf("%s длиннее %d байт", InternalSecretParameter, InternalSecretMaxLength)
	default:
		return nil
	}
}

// validateCoreAPIURL принимает только абсолютный http(s) origin без
// учётных данных, query и fragment: секрет уходит ровно на этот адрес.
func validateCoreAPIURL(value string) error {
	if value == "" {
		return fmt.Errorf("не задан обязательный параметр %s", CoreAPIParameter)
	}
	parsed, err := url.Parse(value)
	if err != nil {
		// Ошибка url.Parse содержит исходную строку, поэтому не возвращается.
		return fmt.Errorf("%s не является корректным URL", CoreAPIParameter)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return fmt.Errorf("%s должен использовать http или https", CoreAPIParameter)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("%s не указывает хост", CoreAPIParameter)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return fmt.Errorf("%s должен содержать только схему, хост и порт", CoreAPIParameter)
	}
	return nil
}

// validate называет параметр, но не раскрывает его значение.
func (c Config) validate() error {
	if c.DatabaseDSN == "" {
		return errors.New("не задан обязательный параметр CHAT_DATABASE_DSN")
	}
	if err := validateDSN(c.DatabaseDSN); err != nil {
		return fmt.Errorf("некорректное значение CHAT_DATABASE_DSN: %w", err)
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
