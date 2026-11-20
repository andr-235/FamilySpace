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
}

// Load читает параметры через getenv и проверяет их.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseDSN: strings.TrimSpace(getenv("CHAT_DATABASE_DSN")),
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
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
