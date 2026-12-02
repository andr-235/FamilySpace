// Package feedtext нормализует и проверяет текст публикаций и комментариев
// Family Feed. Единица длины — кодовая точка Unicode, а не байт, UTF-16
// code unit или графема.
package feedtext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
)

// Kind задаёт продуктовый лимит текста.
type Kind int

const (
	// Post — публикация: не более 50 000 кодовых точек.
	Post Kind = iota
	// Comment — комментарий: не более 5 000 кодовых точек.
	Comment
)

const (
	MaxPostCodePoints    = 50_000
	MaxCommentCodePoints = 5_000
)

// Validate нормализует переводы строк CRLF и CR в LF, проверяет UTF-8,
// отсутствие U+0000, непустоту и лимит кодовых точек. Значимые пробелы и
// содержимое не изменяются; NFC-нормализация не выполняется.
//
// U+0000 — корректная кодовая точка UTF-8, но PostgreSQL text не может её
// хранить. Ввод отклоняется явно и не очищается: автоматическое удаление или
// замена символа скрыли бы потерю данных.
func Validate(source string, kind Kind) (string, int, error) {
	if !utf8.ValidString(source) || containsNUL(source) {
		return "", 0, feederr.New(feederr.InvalidUTF8)
	}

	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	if isBlank(normalized) {
		return "", 0, feederr.New(feederr.EmptyBody)
	}

	count := utf8.RuneCountInString(normalized)
	limit := maxCodePoints(kind)
	if count > limit {
		if kind == Post {
			return "", 0, feederr.New(feederr.PostTooLong)
		}
		return "", 0, feederr.New(feederr.CommentTooLong)
	}
	return normalized, count, nil
}

// Normalize выполняет проверку UTF-8 и отсутствия U+0000, а также
// нормализацию переводов строк. Функция используется парсером Markdown, когда
// лимит проверяется отдельно.
func Normalize(source string) (string, error) {
	if !utf8.ValidString(source) || containsNUL(source) {
		return "", feederr.New(feederr.InvalidUTF8)
	}
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	return strings.ReplaceAll(normalized, "\r", "\n"), nil
}

// CountCodePoints возвращает число кодовых точек в корректной UTF-8 строке.
func CountCodePoints(source string) int {
	return utf8.RuneCountInString(source)
}

func maxCodePoints(kind Kind) int {
	if kind == Post {
		return MaxPostCodePoints
	}
	return MaxCommentCodePoints
}

// containsNUL сообщает, есть ли в строке символ U+0000.
func containsNUL(source string) bool {
	return strings.IndexByte(source, 0) >= 0
}

func isBlank(source string) bool {
	for _, r := range source {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}
