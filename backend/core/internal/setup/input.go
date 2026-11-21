// Package setup выполняет первоначальную настройку семейного пространства:
// единственного владельца, пространство и членство слота 1 в одной транзакции.
//
// Источник истины о состоянии настройки — таблица spaces, а не память
// процесса: после успешной транзакции мастер закрыт и при следующем запуске.
package setup

import (
	"errors"

	"github.com/andr-235/familyspace/core/internal/account"
	"github.com/andr-235/familyspace/core/internal/password"
)

const ownerAuthorAlias = "Участник 1"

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
	normalizedLogin, validLogin := account.NormalizeLogin(login)
	if !validLogin {
		return Input{}, errors.New("логин должен содержать от 3 до 64 символов: латинские буквы, цифры, точку, дефис или подчёркивание")
	}

	normalizedName, err := account.NormalizeDisplayName(displayName)
	if err != nil {
		return Input{}, err
	}

	if err := password.Validate(secret); err != nil {
		return Input{}, err
	}

	return Input{
		Login:       normalizedLogin,
		DisplayName: normalizedName,
		Password:    secret,
	}, nil
}
