package account

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxDisplayNameLength — максимальная длина отображаемого имени в символах.
const maxDisplayNameLength = 100

// NormalizeDisplayName обрезает отображаемое имя по краям и проверяет длину
// 1–100 символов без управляющих символов. Правило общее для первоначальной
// настройки и активации приглашения, поэтому имя участника проверяется так же,
// как имя владельца.
func NormalizeDisplayName(value string) (string, error) {
	normalized := strings.TrimSpace(value)
	length := utf8.RuneCountInString(normalized)
	if length == 0 || length > maxDisplayNameLength {
		return "", errors.New("имя должно содержать от 1 до 100 символов")
	}
	if strings.IndexFunc(normalized, unicode.IsControl) >= 0 {
		return "", errors.New("имя не должно содержать управляющих символов")
	}
	return normalized, nil
}
