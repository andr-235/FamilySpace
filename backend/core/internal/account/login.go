// Package account содержит правила значений учётной записи, общие для
// первоначальной настройки и входа.
package account

import (
	"regexp"
	"strings"
)

// loginPattern — единственный допустимый формат логина. Схема PostgreSQL
// содержит то же ограничение; приложение проверяет его до обращения к базе.
var loginPattern = regexp.MustCompile(`^[a-z0-9._-]{3,64}$`)

// NormalizeLogin приводит логин к виду хранения: обрезает края и переводит в
// нижний регистр. Второе значение сообщает, соответствует ли результат
// допустимому формату.
//
// Одна функция используется и мастером настройки, и входом, поэтому изменение
// регистра или пробелов не создаёт второй логин и не обходит лимит попыток.
func NormalizeLogin(value string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	return normalized, loginPattern.MatchString(normalized)
}
