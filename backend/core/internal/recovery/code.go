// Package recovery выпускает и проверяет резервные коды и краткоживущие
// recovery grants по ADR 0008 и ADR 0010.
//
// Код содержит 100 случайных бит и кодируется 20 символами Crockford Base32.
// В PostgreSQL хранится только SHA-256 канонической формы кода: исходное
// значение существует лишь в ответе клиенту и не может быть восстановлено из
// базы.
//
// Канонизация ввода (общая для генератора и проверки):
//   - удаляются пробельные символы и дефисы-разделители;
//   - строчные латинские буквы переводятся в верхний регистр;
//   - неоднозначные символы Crockford I и L читаются как 1, O — как 0;
//   - символ U и любой символ вне алфавита отклоняются;
//   - после удаления разделителей должно остаться ровно 20 символов.
//
// Хешируется именно каноническая форма без разделителей, поэтому отображение
// группами по пять символов не влияет на проверку.
package recovery

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
)

const (
	// CodeCount — число кодов в одном наборе.
	CodeCount = 10
	// CodeLength — число символов Crockford Base32 в каноническом коде.
	CodeLength = 20
	// BitsPerCode — энтропия одного кода.
	BitsPerCode = 100
	// codeBytes — 13 байт, из которых старшие 4 бита отбрасываются.
	codeBytes = 13
	// GroupSize — размер группы при отображении кода пользователю.
	GroupSize = 5

	// TokenBytes — размер токена recovery grant: 256 бит.
	TokenBytes = 32
)

// crockfordAlphabet — Crockford Base32 без I, L, O и U.
const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	// ErrInvalidCode — общий отказ для неверного, использованного, истёкшего
	// или чужого кода. Причина наружу не различается.
	ErrInvalidCode = errors.New("резервный код недействителен")
	// ErrInvalidGrant — общий отказ для отсутствующего, истёкшего или уже
	// использованного recovery grant.
	ErrInvalidGrant = errors.New("процедура восстановления недействительна")
	// ErrInvalidCredentials — неверный текущий пароль при перевыпуске.
	ErrInvalidCredentials = errors.New("неверный текущий пароль")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
	// ErrRandomSource — отказ криптографического источника случайности.
	ErrRandomSource = errors.New("источник случайных чисел недоступен")
	// ErrCodeSet — набор кодов не сформирован.
	ErrCodeSet = errors.New("набор резервных кодов не сформирован")
)

// Code — каноническая форма резервного кода. Поле закрыто, чтобы значение не
// попало в журнал или ответ случайно: наружу отдаётся только Display.
type Code struct {
	canonical string
}

// canonicalValue возвращает 20 символов без разделителей. Метод нужен
// проверкам и хешированию, а не отображению пользователю.
func (c Code) canonicalValue() string {
	return c.canonical
}

// Display возвращает код группами по пять символов через дефис.
func (c Code) Display() string {
	return formatCanonical(c.canonical)
}

// Hash возвращает SHA-256 канонической формы кода.
func (c Code) Hash() []byte {
	return hashCanonical(c.canonical)
}

// GenerateSet создаёт набор из десяти уникальных кодов из криптографического
// источника. Ошибка источника возвращается до записи в базу.
func GenerateSet() ([]Code, error) {
	return generateSetFrom(rand.Reader)
}

// generateSetFrom отделён от GenerateSet, чтобы тест мог проверить отказ
// источника случайности и детерминированные значения.
func generateSetFrom(reader io.Reader) ([]Code, error) {
	codes := make([]Code, 0, CodeCount)
	seen := make(map[string]struct{}, CodeCount)
	for attempts := 0; len(codes) < CodeCount; attempts++ {
		if attempts >= CodeCount*128 {
			// Источник повторяет значения и не даёт уникальный набор.
			return nil, ErrCodeSet
		}
		code, err := generateCodeFrom(reader)
		if err != nil {
			return nil, err
		}
		if _, exists := seen[code.canonical]; exists {
			continue
		}
		seen[code.canonical] = struct{}{}
		codes = append(codes, code)
	}
	return codes, nil
}

func generateCodeFrom(reader io.Reader) (Code, error) {
	buffer := make([]byte, codeBytes)
	if _, err := io.ReadFull(reader, buffer); err != nil {
		return Code{}, fmt.Errorf("%w: %v", ErrRandomSource, err)
	}
	// Старшие четыре бита отбрасываются: остаётся ровно 100 случайных бит.
	buffer[0] &= 0x0F

	value := new(big.Int).SetBytes(buffer)
	mask := big.NewInt(31)
	encoded := make([]byte, CodeLength)
	for index := CodeLength - 1; index >= 0; index-- {
		shifted := new(big.Int).Rsh(value, uint(5*index))
		digit := new(big.Int).And(shifted, mask).Uint64()
		encoded[index] = crockfordAlphabet[digit]
	}
	return Code{canonical: string(encoded)}, nil
}

// Canonicalize переводит пользовательский ввод в каноническую форму. Второе
// значение false означает, что код заведомо недействителен и база не
// запрашивается.
func Canonicalize(input string) (string, bool) {
	var builder strings.Builder
	builder.Grow(CodeLength)
	for _, symbol := range input {
		switch symbol {
		case ' ', '\t', '\n', '\r', '-':
			continue
		case 'i', 'I', 'l', 'L':
			symbol = '1'
		case 'o', 'O':
			symbol = '0'
		case 'u', 'U':
			return "", false
		}
		if symbol >= 'a' && symbol <= 'z' {
			symbol -= 'a' - 'A'
		}
		if !strings.ContainsRune(crockfordAlphabet, symbol) {
			return "", false
		}
		builder.WriteRune(symbol)
		if builder.Len() > CodeLength {
			return "", false
		}
	}
	if builder.Len() != CodeLength {
		return "", false
	}
	return builder.String(), true
}

// Parse проверяет и канонизирует ввод.
func Parse(input string) (Code, error) {
	canonical, ok := Canonicalize(input)
	if !ok {
		return Code{}, ErrInvalidCode
	}
	return Code{canonical: canonical}, nil
}

// HashInput канонизирует ввод и возвращает SHA-256. false означает, что ввод
// не является кодом Crockford Base32 допустимой длины.
func HashInput(input string) ([]byte, bool) {
	canonical, ok := Canonicalize(input)
	if !ok {
		return nil, false
	}
	return hashCanonical(canonical), true
}

func formatCanonical(canonical string) string {
	if canonical == "" {
		return ""
	}
	var builder strings.Builder
	builder.Grow(len(canonical) + len(canonical)/GroupSize)
	for index, symbol := range canonical {
		if index > 0 && index%GroupSize == 0 {
			builder.WriteByte('-')
		}
		builder.WriteRune(symbol)
	}
	return builder.String()
}

func hashCanonical(canonical string) []byte {
	sum := sha256.Sum256([]byte(canonical))
	return sum[:]
}
