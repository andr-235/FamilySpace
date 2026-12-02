package emoji

import (
	"errors"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
)

func reactionCode(t *testing.T, err error) feederr.Code {
	t.Helper()
	var typed *feederr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("ожидалась feederr-ошибка, получено %T", err)
	}
	return typed.Code
}

func TestValidateReactionCanonicalForms(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		canonical string
	}{
		{"сердце без селектора", "\u2764", "\u2764\uFE0F"},
		{"сердце fully-qualified", "\u2764\uFE0F", "\u2764\uFE0F"},
		{"палец", "\U0001F44D", "\U0001F44D"},
		{"палец с оттенком", "\U0001F44D\U0001F3FD", "\U0001F44D\U0001F3FD"},
		{"флаг", "\U0001F1E6\U0001F1E8", "\U0001F1E6\U0001F1E8"},
		{"keycap без VS16", "1\u20E3", "1\uFE0F\u20E3"},
		{"keycap fully-qualified", "1\uFE0F\u20E3", "1\uFE0F\u20E3"},
		{"ZWJ", "\U0001F469\u200D\U0001F4BB", "\U0001F469\u200D\U0001F4BB"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := ValidateReaction(test.input)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if got != test.canonical {
				t.Fatalf("каноническая форма = %q, ожидалась %q", got, test.canonical)
			}
		})
	}
}

func TestValidateReactionDistinguishesSkinTone(t *testing.T) {
	plain, err := ValidateReaction("\U0001F44D")
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	toned, err := ValidateReaction("\U0001F44D\U0001F3FD")
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if plain == toned {
		t.Fatalf("оттенок кожи не различается: %q", plain)
	}
}

func TestValidateReactionRejectsInvalidForms(t *testing.T) {
	cases := map[string]string{
		"пусто":          "",
		"повторный VS16": "\u2764\uFE0F\uFE0F",
		"VS15":           "\u2764\uFE0E",
		"VS16 в недопустимой позиции": "\U0001F600\uFE0F",
		"лишний ZWJ":                   "\U0001F468\u200D",
		"двойной ZWJ":                  "\U0001F468\u200D\u200D\U0001F469",
		"одиночный компонент":          "\U0001F3FB",
		"неполная последовательность":  "\U0001F469\u200D",
		"две эмодзи":                   "\U0001F600\U0001F600",
		"произвольный текст":           "привет",
		"keycap с лишним VS16":         "1\uFE0F\u20E3\uFE0F",
		"неканоническая NFC-форма":     "e\u0301",
		"некорректный UTF-8":           string([]byte{0xff}),
		"превышение 64 байт":           strings.Repeat("\U0001F600", 17),
		"превышение 10 кодовых точек":  strings.Repeat("\U0001F600", 11),
		"суррогатная половина в UTF-8": string([]byte{0xed, 0xa0, 0x80}),
		"латинская буква с селектором": "a\uFE0F",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ValidateReaction(input); err == nil {
				t.Fatal("недопустимая реакция принята")
			} else if reactionCode(t, err) != feederr.InvalidReaction {
				t.Fatalf("код = %s, ожидался invalid_reaction", reactionCode(t, err))
			}
		})
	}
}

func TestAllOfficialKeysAccepted(t *testing.T) {
	if len(canonicalTable) != EntryCount {
		t.Fatalf("таблица содержит %d записей, ожидалось %d", len(canonicalTable), EntryCount)
	}
	for key, expected := range canonicalTable {
		got, err := ValidateReaction(key)
		if err != nil {
			t.Fatalf("ключ %X отклонён: %v", []byte(key), err)
		}
		if got != expected {
			t.Fatalf("ключ %X: каноническая форма %X, ожидалась %X", []byte(key), []byte(got), []byte(expected))
		}
	}
}

func TestValidateReactionDoesNotRemoveSelectors(t *testing.T) {
	got, err := ValidateReaction("\u2764\uFE0F")
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if !strings.Contains(got, "\uFE0F") {
		t.Fatalf("U+FE0F удалён: %q", got)
	}
	if got != "\u2764\uFE0F" {
		t.Fatalf("форма изменена: %q", got)
	}
}
