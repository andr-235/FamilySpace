// Package setup выполняет первоначальную настройку семейного пространства:
// единственного владельца, пространство и членство слота 1 в одной транзакции.
//
// Источник истины о состоянии настройки — таблица spaces, а не память
// процесса: после успешной транзакции мастер закрыт и при следующем запуске.
package setup

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/password"
)

const (
	maxDisplayNameLength = 100
	ownerAuthorAlias     = "Участник 1"
)

var loginPattern = regexp.MustCompile(`^[a-z0-9._-]{3,64}$`)

// Input — данные первого владельца после нормализации.
type Input struct {
	Login       string
	DisplayName string
	Password    string
}

// Normalize проверяет и нормализует данные первого владельца.
//
// Логин приводится к нижнему регистру и обрезается по краям: уникальность в
// схеме регистронезависима. Отображаемое имя обрезается по краям. Пароль
// принимается как есть — ADR 0008 запрещает обрезку и нормализацию секрета.
func Normalize(login, displayName, secret string) (Input, error) {
	input := Input{
		Login:       strings.ToLower(strings.TrimSpace(login)),
		DisplayName: strings.TrimSpace(displayName),
		Password:    secret,
	}

	if !loginPattern.MatchString(input.Login) {
		return Input{}, errors.New("логин должен содержать от 3 до 64 символов: латинские буквы, цифры, точку, дефис или подчёркивание")
	}

	nameLength := utf8.RuneCountInString(input.DisplayName)
	if nameLength == 0 || nameLength > maxDisplayNameLength {
		return Input{}, errors.New("имя должно содержать от 1 до 100 символов")
	}
	if strings.IndexFunc(input.DisplayName, unicode.IsControl) >= 0 {
		return Input{}, errors.New("имя не должно содержать управляющих символов")
	}

	if err := password.Validate(input.Password); err != nil {
		return Input{}, err
	}
	return input, nil
}
