package feedtext

import (
	"errors"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
)

func errorCode(t *testing.T, err error) feederr.Code {
	t.Helper()
	var typed *feederr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("ожидалась ошибка feederr, получено %T: %v", err, err)
	}
	return typed.Code
}

func TestPostCodePointBoundaries(t *testing.T) {
	cases := []struct {
		name string
		size int
		code feederr.Code
		ok   bool
	}{
		{"49 999", 49_999, "", true},
		{"50 000", 50_000, "", true},
		{"50 001", 50_001, feederr.PostTooLong, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			value, count, err := Validate(strings.Repeat("я", test.size), Post)
			if test.ok {
				if err != nil {
					t.Fatalf("граничное значение отклонено: %v", err)
				}
				if count != test.size || len([]rune(value)) != test.size {
					t.Fatalf("count = %d, len = %d, ожидалось %d", count, len([]rune(value)), test.size)
				}
				return
			}
			if err == nil || errorCode(t, err) != test.code {
				t.Fatalf("ошибка = %v, ожидался код %s", err, test.code)
			}
		})
	}
}

func TestCommentCodePointBoundaries(t *testing.T) {
	cases := []struct {
		name string
		size int
		code feederr.Code
		ok   bool
	}{
		{"4 999", 4_999, "", true},
		{"5 000", 5_000, "", true},
		{"5 001", 5_001, feederr.CommentTooLong, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := Validate(strings.Repeat("a", test.size), Comment)
			if test.ok && err != nil {
				t.Fatalf("граничное значение отклонено: %v", err)
			}
			if !test.ok && (err == nil || errorCode(t, err) != test.code) {
				t.Fatalf("ошибка = %v, ожидался код %s", err, test.code)
			}
		})
	}
}

func TestCodePointCounting(t *testing.T) {
	cases := []struct {
		name  string
		value string
		count int
	}{
		{"ASCII", "Family", 6},
		{"кириллица", "Семья", 5},
		{"эмодзи вне BMP", "😀", 1},
		{"составной ZWJ", "👨‍👩‍👧‍👦", 7},
		{"комбинируемый символ", "e\u0301", 2},
		{"флаг", "🇷🇺", 2},
		{"keycap", "1\uFE0F\u20E3", 3},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := CountCodePoints(test.value); got != test.count {
				t.Fatalf("CountCodePoints = %d, ожидалось %d", got, test.count)
			}
			_, got, err := Validate(test.value, Post)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if got != test.count {
				t.Fatalf("Validate count = %d, ожидалось %d", got, test.count)
			}
		})
	}
}

func TestLineEndings(t *testing.T) {
	cases := map[string]string{
		"CRLF": "первая\r\nвторая\r\n",
		"CR":   "первая\rвторая\r",
		"LF":   "первая\nвторая\n",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			value, _, err := Validate(input, Post)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if strings.ContainsRune(value, '\r') {
				t.Fatalf("CR не нормализован: %q", value)
			}
			if value != "первая\nвторая\n" {
				t.Fatalf("нормализация = %q", value)
			}
		})
	}
}

func TestWhitespaceOnly(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"\t\n\r\n",
		"\u00a0",
		"\u2003\u2009",
		"\u2028",
	}
	for _, input := range cases {
		if _, _, err := Validate(input, Post); err == nil || errorCode(t, err) != feederr.EmptyBody {
			t.Fatalf("ввод %q: ошибка = %v, ожидался empty_body", input, err)
		}
	}
}

func TestSignificantWhitespacePreserved(t *testing.T) {
	input := "  первая  строка \n\n вторая\tстрока  "
	value, _, err := Validate(input, Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if value != input {
		t.Fatalf("значимые пробелы изменены: %q", value)
	}
}

func TestNoNFCNormalization(t *testing.T) {
	input := "e\u0301"
	value, _, err := Validate(input, Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if value != input {
		t.Fatalf("текст нормализован в NFC: %q", value)
	}
	if value == "\u00e9" {
		t.Fatal("текст не должен нормализоваться в NFC")
	}
}

func TestInvalidUTF8(t *testing.T) {
	inputs := [][]byte{
		{0xff},
		{'a', 0xc3},
		{0xed, 0xa0, 0x80},
	}
	for _, input := range inputs {
		if _, _, err := Validate(string(input), Post); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
			t.Fatalf("ввод %X: ошибка = %v, ожидался invalid_utf8", input, err)
		}
	}
}

func TestInvalidUTF8WinsOverEmptyBody(t *testing.T) {
	if _, _, err := Validate(string([]byte{0xff}), Post); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
		t.Fatalf("ошибка = %v, ожидался invalid_utf8", err)
	}
}

func TestNULRejectedAtAnyPosition(t *testing.T) {
	cases := map[string]string{
		"только NUL":       "\x00",
		"несколько NUL":    "\x00\x00",
		"в начале":         "\x00текст",
		"в середине":       "тек\x00ст",
		"в конце":          "текст\x00",
		"между переводами": "а\n\x00\nб",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Validate(input, Post); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
				t.Fatalf("Validate: ошибка = %v, ожидался invalid_utf8", err)
			}
			if _, err := Normalize(input); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
				t.Fatalf("Normalize: ошибка = %v, ожидался invalid_utf8", err)
			}
		})
	}
	if _, _, err := Validate("\x00", Comment); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
		t.Fatalf("комментарий из NUL: ошибка = %v, ожидался invalid_utf8", err)
	}
	if _, _, err := Validate("текст\x00", Comment); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
		t.Fatalf("комментарий с NUL: ошибка = %v, ожидался invalid_utf8", err)
	}
}

func TestLiteralBackslashUNULSequenceAccepted(t *testing.T) {
	for _, input := range []string{`\u0000`, `\\u0000`, `текст \u0000 текст`} {
		value, count, err := Validate(input, Post)
		if err != nil {
			t.Fatalf("буквальная последовательность %q отклонена: %v", input, err)
		}
		if value != input {
			t.Fatalf("буквальная последовательность изменена: %q → %q", input, value)
		}
		if want := len([]rune(input)); count != want {
			t.Fatalf("count = %d, ожидалось %d", count, want)
		}
	}
}

func TestNoNULRegressionForValidUnicode(t *testing.T) {
	input := "Семья 👨‍👩‍👧‍👦, e\u0301, 🇷🇺, 1\uFE0F\u20E3"
	value, _, err := Validate(input, Post)
	if err != nil {
		t.Fatalf("корректный Unicode отклонён: %v", err)
	}
	if value != input {
		t.Fatalf("корректный Unicode изменён: %q", value)
	}
}
