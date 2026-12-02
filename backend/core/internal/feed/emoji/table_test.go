package emoji

import (
	"testing"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func TestTableStatistics(t *testing.T) {
	if SourceVersion != "18.0" {
		t.Fatalf("SourceVersion = %q, ожидалось 18.0", SourceVersion)
	}
	if SourceSHA256 != "8F3735CDA1F92A779D78AF67CF86066BB1F07143DC22F2AC29394D9BC57AB21A" {
		t.Fatalf("SourceSHA256 = %q", SourceSHA256)
	}
	if MaxSequenceBytes != 64 {
		t.Fatalf("MaxSequenceBytes = %d, ожидалось 64", MaxSequenceBytes)
	}
	if MaxSequenceCodePoints != 10 {
		t.Fatalf("MaxSequenceCodePoints = %d, ожидалось 10", MaxSequenceCodePoints)
	}
	if EntryCount != 5235 || len(canonicalTable) != EntryCount {
		t.Fatalf("записей %d (EntryCount %d), ожидалось 5235", len(canonicalTable), EntryCount)
	}
	if CanonicalCount != 3963 {
		t.Fatalf("CanonicalCount = %d, ожидалось 3963", CanonicalCount)
	}

	canonical := make(map[string]struct{})
	for _, value := range canonicalTable {
		canonical[value] = struct{}{}
	}
	if len(canonical) != CanonicalCount {
		t.Fatalf("уникальных canonical %d, ожидалось %d", len(canonical), CanonicalCount)
	}
}

func TestTableContainsOfficialForms(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		canonical string
	}{
		{"одиночный эмодзи", "\U0001F600", "\U0001F600"},
		{"сердце fully-qualified", "\u2764\uFE0F", "\u2764\uFE0F"},
		{"сердце как официальный алиас", "\u2764", "\u2764\uFE0F"},
		{"модификатор оттенка кожи", "\U0001F44D\U0001F3FD", "\U0001F44D\U0001F3FD"},
		{"ZWJ-последовательность", "\U0001F469\u200D\U0001F4BB", "\U0001F469\u200D\U0001F4BB"},
		{"флаг", "\U0001F1E6\U0001F1E8", "\U0001F1E6\U0001F1E8"},
		{"keycap fully-qualified", "\u0031\uFE0F\u20E3", "\u0031\uFE0F\u20E3"},
		{"keycap как официальный алиас", "\u0031\u20E3", "\u0031\uFE0F\u20E3"},
		{"радужный флаг", "\U0001F3F3\uFE0F\u200D\U0001F308", "\U0001F3F3\uFE0F\u200D\U0001F308"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := Canonical(testCase.input)
			if !ok {
				t.Fatalf("допустимая форма отсутствует в таблице")
			}
			if got != testCase.canonical {
				t.Fatalf("цель не совпадает с канонической формой")
			}
		})
	}
}

func TestTableRejectsInvalidSequences(t *testing.T) {
	invalid := map[string]string{
		"повторный VS16":                   "\u2764\uFE0F\uFE0F",
		"VS16 в недопустимой позиции":      "\U0001F600\uFE0F",
		"недопустимый VS15":                "\u2764\uFE0E",
		"лишний ZWJ в конце":               "\U0001F468\u200D",
		"двойной ZWJ":                      "\U0001F468\u200D\u200D\U0001F469",
		"неполная ZWJ-последовательность":  "\U0001F469\u200D",
		"одиночный компонент оттенка кожи": "\U0001F3FB",
		"две эмодзи подряд":                "\U0001F600\U0001F600",
		"произвольный текст":               "hello",
		"keycap с лишним VS16":             "\u0031\uFE0F\u20E3\uFE0F",
	}
	for name, value := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, ok := Canonical(value); ok {
				t.Fatalf("недопустимая форма попала в таблицу")
			}
		})
	}
}

func TestTableExcludesComponents(t *testing.T) {
	for r := rune(0x1F3FB); r <= 0x1F3FF; r++ {
		if _, ok := Canonical(string(r)); ok {
			t.Fatalf("компонент U+%04X попал в таблицу", r)
		}
	}
}

func TestTableIsNFCStable(t *testing.T) {
	for key, value := range canonicalTable {
		if normalized := norm.NFC.String(key); normalized != key {
			t.Fatalf("ключ нестабилен в NFC: %X", []byte(key))
		}
		if normalized := norm.NFC.String(value); normalized != value {
			t.Fatalf("значение нестабильно в NFC: %X", []byte(value))
		}
	}
}

func TestTableLengthBounds(t *testing.T) {
	for key, value := range canonicalTable {
		if len(key) > MaxSequenceBytes {
			t.Fatalf("ключ длиннее %d байт: %d", MaxSequenceBytes, len(key))
		}
		if utf8.RuneCountInString(key) > MaxSequenceCodePoints {
			t.Fatalf("ключ длиннее %d кодовых точек", MaxSequenceCodePoints)
		}
		if len(value) > MaxSequenceBytes {
			t.Fatalf("значение длиннее %d байт", MaxSequenceBytes)
		}
		if utf8.RuneCountInString(value) > MaxSequenceCodePoints {
			t.Fatalf("значение длиннее %d кодовых точек", MaxSequenceCodePoints)
		}
	}
}

func TestTableValuesAreIdentityKeys(t *testing.T) {
	for key, value := range canonicalTable {
		canonical, ok := Canonical(value)
		if !ok {
			t.Fatalf("значение для ключа %X отсутствует среди ключей", []byte(key))
		}
		if canonical != value {
			t.Fatalf("каноническая форма отображается не на себя")
		}
	}
}

func TestTableHasNoEmptyOrNonUTF8Keys(t *testing.T) {
	for key := range canonicalTable {
		if key == "" {
			t.Fatal("пустой ключ в таблице")
		}
		if !utf8.ValidString(key) {
			t.Fatalf("некорректный UTF-8 в ключе: %X", []byte(key))
		}
	}
}
