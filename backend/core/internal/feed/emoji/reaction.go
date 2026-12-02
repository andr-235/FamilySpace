package emoji

import (
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	"golang.org/x/text/unicode/norm"
)

// MaxReactionBytes — верхняя граница хранения реакции.
const MaxReactionBytes = 64

// MaxReactionCodePoints — верхняя граница числа кодовых точек реакции.
const MaxReactionCodePoints = 10

// ValidateReaction проверяет и канонизирует Unicode-реакцию. Вход не
// нормализуется: неканоническая NFC-форма отклоняется, а возвращается
// официальная fully-qualified форма из таблицы.
func ValidateReaction(value string) (string, error) {
	if value == "" {
		return "", feederr.New(feederr.InvalidReaction)
	}
	if !utf8.ValidString(value) {
		return "", feederr.New(feederr.InvalidReaction)
	}
	if len(value) > MaxReactionBytes || utf8.RuneCountInString(value) > MaxReactionCodePoints {
		return "", feederr.New(feederr.InvalidReaction)
	}
	if !norm.NFC.IsNormalString(value) {
		return "", feederr.New(feederr.InvalidReaction)
	}
	canonical, ok := Canonical(value)
	if !ok {
		return "", feederr.New(feederr.InvalidReaction)
	}
	return canonical, nil
}
