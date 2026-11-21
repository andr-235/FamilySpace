// Package password хеширует и проверяет пароли Argon2id по ADR 0008.
//
// Пароль не хранится и не нормализуется: строка принимается как есть, включая
// пробелы по краям. В базе лежит только PHC-строка Argon2id с солью и
// параметрами, поэтому проверка не требует отдельных столбцов.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	// MinLength и MaxLength заданы в символах, а не в байтах.
	MinLength = 12
	MaxLength = 1024

	saltLength = 16
	keyLength  = 32

	// Параметры ADR 0008: v=19, 64 MiB, 3 итерации, параллелизм 2.
	memoryKiB   = 64 * 1024
	iterations  = 3
	parallelism = 2

	// maxParallel ограничивает одновременные хеширования: каждое занимает
	// 64 MiB памяти.
	maxParallel = 2
)

// ErrLength — единственное сообщение о неверной длине пароля. Значение
// пароля в ошибку не попадает.
var ErrLength = fmt.Errorf("пароль должен содержать от %d до %d символов", MinLength, MaxLength)

// ErrHash — общее описание недопустимого или повреждённого хеша.
var ErrHash = errors.New("хеш пароля имеет недопустимый формат")

// parallelSlots работает как семафор: одновременно выполняется не более двух
// хеширований на процесс.
var parallelSlots = make(chan struct{}, maxParallel)

// Validate проверяет длину пароля в символах. Состав символов не ограничен.
func Validate(value string) error {
	length := utf8.RuneCountInString(value)
	if length < MinLength || length > MaxLength {
		return ErrLength
	}
	return nil
}

// Hash возвращает PHC-строку Argon2id в виде байтов для столбца bytea.
func Hash(value string) ([]byte, error) {
	if err := Validate(value); err != nil {
		return nil, err
	}

	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		// crypto/rand по документации не возвращает ошибку, но значение
		// пароля не должно попасть в текст даже теоретической ошибки.
		return nil, errors.New("источник случайных чисел недоступен")
	}

	acquire()
	// release в defer: паника внутри IDKey не должна навсегда занимать слот
	// семафора и блокировать остальные операции с паролем.
	defer release()
	key := argon2.IDKey([]byte(value), salt, iterations, memoryKiB, parallelism, keyLength)

	encoded := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memoryKiB, iterations, parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
	return []byte(encoded), nil
}

// Verify сравнивает пароль с сохранённым хешем за постоянное время.
// Повреждённый хеш возвращает ErrHash, а не панику и не значение пароля.
func Verify(value string, encoded []byte) (bool, error) {
	parameters, salt, expected, err := parse(encoded)
	if err != nil {
		return false, err
	}
	if utf8.RuneCountInString(value) > MaxLength {
		// Слишком длинный ввод не должен тратить память на хеширование.
		return false, nil
	}

	acquire()
	defer release()
	actual := argon2.IDKey([]byte(value), salt, parameters.iterations,
		parameters.memoryKiB, parameters.parallelism, uint32(len(expected)))

	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

type hashParameters struct {
	memoryKiB   uint32
	iterations  uint32
	parallelism uint8
}

func parse(encoded []byte) (hashParameters, []byte, []byte, error) {
	// Формат: $argon2id$v=19$m=65536,t=3,p=2$<salt>$<key>
	parts := strings.Split(string(encoded), "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return hashParameters{}, nil, nil, ErrHash
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return hashParameters{}, nil, nil, ErrHash
	}

	parameters, err := parseParameters(parts[3])
	if err != nil {
		return hashParameters{}, nil, nil, err
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != saltLength {
		return hashParameters{}, nil, nil, ErrHash
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) != keyLength {
		return hashParameters{}, nil, nil, ErrHash
	}
	return parameters, salt, key, nil
}

func parseParameters(value string) (hashParameters, error) {
	var parameters hashParameters
	var seenM, seenT, seenP bool
	for _, field := range strings.Split(value, ",") {
		name, raw, ok := strings.Cut(field, "=")
		if !ok {
			return hashParameters{}, ErrHash
		}
		number, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return hashParameters{}, ErrHash
		}
		switch name {
		case "m":
			if seenM {
				return hashParameters{}, ErrHash
			}
			// Верхняя граница защищает от повреждённого хеша с абсурдным
			// расходом памяти.
			if number == 0 || number > 1024*1024 {
				return hashParameters{}, ErrHash
			}
			parameters.memoryKiB = uint32(number)
			seenM = true
		case "t":
			if seenT || number == 0 || number > 16 {
				return hashParameters{}, ErrHash
			}
			parameters.iterations = uint32(number)
			seenT = true
		case "p":
			if seenP || number == 0 || number > 16 {
				return hashParameters{}, ErrHash
			}
			parameters.parallelism = uint8(number)
			seenP = true
		default:
			return hashParameters{}, ErrHash
		}
	}
	if !seenM || !seenT || !seenP {
		// Все три параметра обязательны, иначе IDKey получит нулевое
		// значение и запаникует.
		return hashParameters{}, ErrHash
	}
	return parameters, nil
}

func acquire() {
	parallelSlots <- struct{}{}
}

func release() {
	<-parallelSlots
}
