package recovery

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
)

// failingReader имитирует отказ криптографического источника.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("нет энтропии")
}

func TestGenerateSetShapeAndUniqueness(t *testing.T) {
	t.Parallel()

	codes, err := GenerateSet()
	if err != nil {
		t.Fatalf("GenerateSet() вернул ошибку: %v", err)
	}
	if len(codes) != CodeCount {
		t.Fatalf("кодов %d, ожидалось %d", len(codes), CodeCount)
	}

	seen := make(map[string]struct{}, CodeCount)
	for _, code := range codes {
		canonical := code.canonicalValue()
		if len(canonical) != CodeLength {
			t.Fatalf("длина канонического кода %d, ожидалась %d", len(canonical), CodeLength)
		}
		for _, symbol := range canonical {
			if !strings.ContainsRune(crockfordAlphabet, symbol) {
				t.Fatalf("код содержит символ вне Crockford Base32: %q", symbol)
			}
		}
		display := code.Display()
		if len(display) != CodeLength+CodeLength/GroupSize-1 {
			t.Fatalf("отображение %q имеет длину %d", display, len(display))
		}
		for index, symbol := range display {
			if (index+1)%6 == 0 {
				if symbol != '-' {
					t.Fatalf("в отображении %q нет разделителя на позиции %d", display, index)
				}
				continue
			}
			if symbol == '-' {
				t.Fatalf("отображение %q содержит лишний разделитель", display)
			}
		}
		if _, exists := seen[canonical]; exists {
			t.Fatalf("набор содержит дубликат %q", canonical)
		}
		seen[canonical] = struct{}{}
	}
}

func TestGenerateSetUsesOneHundredBits(t *testing.T) {
	t.Parallel()

	zero, err := generateCodeFrom(bytes.NewReader(make([]byte, codeBytes)))
	if err != nil {
		t.Fatalf("нулевой источник вернул ошибку: %v", err)
	}
	if got := zero.canonicalValue(); got != "00000000000000000000" {
		t.Fatalf("нулевой код = %q", got)
	}

	ones := bytes.Repeat([]byte{0xFF}, codeBytes)
	maximum, err := generateCodeFrom(bytes.NewReader(ones))
	if err != nil {
		t.Fatalf("источник единиц вернул ошибку: %v", err)
	}
	if got := maximum.canonicalValue(); got != strings.Repeat("Z", CodeLength) {
		t.Fatalf("максимальный код = %q", got)
	}

	// Старшие четыре бита 13-го байта не участвуют: иначе код содержал бы
	// 104 бита и не помещался в 20 символов.
	withHighBits := append([]byte{0xF0}, make([]byte, codeBytes-1)...)
	masked, err := generateCodeFrom(bytes.NewReader(withHighBits))
	if err != nil {
		t.Fatalf("источник со старшими битами вернул ошибку: %v", err)
	}
	if masked.canonicalValue() != zero.canonicalValue() {
		t.Fatalf("старшие четыре бита попали в код: %q", masked.canonicalValue())
	}
}

func TestGenerateSetFromDeterministicSourceIsUnique(t *testing.T) {
	t.Parallel()

	buffer := make([]byte, CodeCount*codeBytes)
	for index := 0; index < CodeCount; index++ {
		buffer[index*codeBytes] = byte(index)
	}
	codes, err := generateSetFrom(bytes.NewReader(buffer))
	if err != nil {
		t.Fatalf("generateSetFrom() вернул ошибку: %v", err)
	}
	if len(codes) != CodeCount {
		t.Fatalf("кодов %d, ожидалось %d", len(codes), CodeCount)
	}
	seen := make(map[string]struct{}, CodeCount)
	for _, code := range codes {
		if _, exists := seen[code.canonicalValue()]; exists {
			t.Fatalf("детерминированный набор содержит дубликат %q", code.canonicalValue())
		}
		seen[code.canonicalValue()] = struct{}{}
	}
}

func TestGenerateSetRejectsFailingSource(t *testing.T) {
	t.Parallel()

	if _, err := generateSetFrom(failingReader{}); !errors.Is(err, ErrRandomSource) {
		t.Fatalf("ошибка источника = %v, ожидался ErrRandomSource", err)
	}
}

// repeatingReader всегда возвращает одни и те же байты.
type repeatingReader struct{}

func (repeatingReader) Read(p []byte) (int, error) {
	for index := range p {
		p[index] = 0
	}
	return len(p), nil
}

func TestGenerateSetRejectsRepeatingSource(t *testing.T) {
	t.Parallel()

	if _, err := generateSetFrom(repeatingReader{}); !errors.Is(err, ErrCodeSet) {
		t.Fatalf("повторяющийся источник = %v, ожидался ErrCodeSet", err)
	}
}

func TestCanonicalize(t *testing.T) {
	t.Parallel()

	canonical := "0123456789ABCDEFGHJK"
	tests := []struct {
		name   string
		input  string
		want   string
		wantOK bool
	}{
		{name: "канонический", input: canonical, want: canonical, wantOK: true},
		{name: "нижний регистр и группы", input: "01234-56789-abcde-fghjk", want: canonical, wantOK: true},
		{name: "пробелы", input: " 01234 56789 ABCDE FGHJK ", want: canonical, wantOK: true},
		{name: "неоднозначные I и L", input: "0123456789ABCDEFGHJK", want: canonical, wantOK: true},
		{name: "I как 1", input: "0123456789ABCDEFGHJI", want: "0123456789ABCDEFGHJ1", wantOK: true},
		{name: "L как 1", input: "0123456789ABCDEFGHJL", want: "0123456789ABCDEFGHJ1", wantOK: true},
		{name: "O как 0", input: "O123456789ABCDEFGHJK", want: "0123456789ABCDEFGHJK", wantOK: true},
		{name: "U запрещён", input: "U123456789ABCDEFGHJK", wantOK: false},
		{name: "короткий", input: "0123", wantOK: false},
		{name: "длинный", input: canonical + "0", wantOK: false},
		{name: "недопустимый символ", input: "0123456789ABCDEFGHJ!", wantOK: false},
		{name: "пустой", input: "", wantOK: false},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := Canonicalize(test.input)
			if ok != test.wantOK {
				t.Fatalf("Canonicalize(%q) ok = %t, ожидалось %t", test.input, ok, test.wantOK)
			}
			if ok && got != test.want {
				t.Fatalf("Canonicalize(%q) = %q, ожидалось %q", test.input, got, test.want)
			}
		})
	}
}

func TestHashInputUsesCanonicalForm(t *testing.T) {
	t.Parallel()

	display := "01234-56789-ABCDE-FGHJK"
	canonical := "0123456789ABCDEFGHJK"
	displayHash, ok := HashInput(display)
	if !ok {
		t.Fatal("HashInput отклонил корректное отображение")
	}
	canonicalHash, ok := HashInput(canonical)
	if !ok {
		t.Fatal("HashInput отклонил каноническую форму")
	}
	if !bytes.Equal(displayHash, canonicalHash) {
		t.Fatal("хеш зависит от разделителей")
	}
	expected := sha256.Sum256([]byte(canonical))
	if !bytes.Equal(displayHash, expected[:]) {
		t.Fatal("хеш не является SHA-256 канонической формы")
	}
	if len(displayHash) != sha256.Size {
		t.Fatalf("длина хеша %d, ожидалось %d", len(displayHash), sha256.Size)
	}
}

func TestGrantTokenShape(t *testing.T) {
	t.Parallel()

	token, err := newGrantToken()
	if err != nil {
		t.Fatalf("newGrantToken() вернул ошибку: %v", err)
	}
	if len(token) != 43 {
		t.Fatalf("длина токена %d, ожидалось 43", len(token))
	}
	if _, err := newGrantTokenFrom(failingReader{}); !errors.Is(err, ErrRandomSource) {
		t.Fatalf("ошибка источника = %v, ожидался ErrRandomSource", err)
	}
}
