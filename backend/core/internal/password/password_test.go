package password

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "минимальная длина", value: strings.Repeat("a", MinLength)},
		{name: "максимальная длина", value: strings.Repeat("a", MaxLength)},
		{name: "кириллица в символах", value: strings.Repeat("я", MinLength)},
		{name: "пробелы по краям сохраняются", value: "  " + strings.Repeat("a", MinLength) + "  "},
		{name: "короче минимума", value: strings.Repeat("a", MinLength-1), wantErr: true},
		{name: "длиннее максимума", value: strings.Repeat("a", MaxLength+1), wantErr: true},
		{name: "пустой", value: "", wantErr: true},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := Validate(test.value)
			if test.wantErr {
				if err == nil {
					t.Fatal("Validate() принял недопустимую длину")
				}
				if strings.Contains(err.Error(), test.value) && test.value != "" {
					t.Fatalf("ошибка раскрывает пароль: %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() отклонил допустимый пароль: %v", err)
			}
		})
	}
}

func TestHashAndVerify(t *testing.T) {
	t.Parallel()

	secret := "correct horse battery staple"
	encoded, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}

	text := string(encoded)
	if !strings.HasPrefix(text, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("хеш не содержит параметров ADR 0008: %q", text)
	}
	if strings.Contains(text, secret) {
		t.Fatal("хеш содержит исходный пароль")
	}
	if len(encoded) > 200 {
		t.Fatalf("хеш неожиданно длинный: %d байт", len(encoded))
	}

	ok, err := Verify(secret, encoded)
	if err != nil {
		t.Fatalf("Verify() вернул ошибку: %v", err)
	}
	if !ok {
		t.Fatal("Verify() не подтвердил правильный пароль")
	}

	ok, err = Verify(secret+"!", encoded)
	if err != nil {
		t.Fatalf("Verify() вернул ошибку для неверного пароля: %v", err)
	}
	if ok {
		t.Fatal("Verify() принял неверный пароль")
	}
}

func TestHashUsesDistinctSalts(t *testing.T) {
	t.Parallel()

	secret := "same password value"
	first, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}
	second, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("два хеша одного пароля совпали: соль не случайна")
	}
}

func TestVerifyRejectsMalformedHash(t *testing.T) {
	t.Parallel()

	secret := "valid password value"
	encoded, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}

	parts := strings.Split(string(encoded), "$")
	tests := map[string][]byte{
		"пусто":              nil,
		"не PHC":             []byte("plain text"),
		"другая функция":     []byte(strings.Replace(string(encoded), "argon2id", "argon2i", 1)),
		"другая версия":      []byte(strings.Replace(string(encoded), "v=19", "v=16", 1)),
		"без соли":           []byte(strings.Join(append(parts[:4], parts[5]), "$")),
		"повреждённая соль":  []byte(strings.Replace(string(encoded), parts[4], "***", 1)),
		"повреждённый ключ":  []byte(strings.Replace(string(encoded), parts[5], parts[5][:8], 1)),
		"абсурдная память":   []byte(strings.Replace(string(encoded), "m=65536", "m=999999999", 1)),
		"неизвестный парам.": []byte(strings.Replace(string(encoded), "p=2", "x=2", 1)),
		"дублированная память": []byte(strings.Replace(string(encoded),
			"m=65536,t=3,p=2", "m=65536,m=65536,t=3", 1)),
	}

	for name, value := range tests {
		name, value := name, value
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ok, err := Verify(secret, value)
			if err == nil {
				t.Fatalf("Verify() принял повреждённый хеш (ok=%t)", ok)
			}
			if ok {
				t.Fatal("Verify() подтвердил пароль по повреждённому хешу")
			}
			if strings.Contains(err.Error(), string(value)) && len(value) > 0 {
				t.Fatalf("ошибка раскрывает хеш: %q", err)
			}
		})
	}
}

func TestCorruptHashDoesNotBlockHashing(t *testing.T) {
	secret := "valid password value"
	encoded, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}
	corrupt := []byte(strings.Replace(string(encoded),
		"m=65536,t=3,p=2", "m=65536,m=65536,t=3", 1))

	for i := 0; i < maxParallel+1; i++ {
		ok, err := Verify(secret, corrupt)
		if !errors.Is(err, ErrHash) || ok {
			t.Fatalf("Verify() с повреждённым хешем: ok=%t err=%v, ожидался ErrHash", ok, err)
		}
	}

	done := make(chan error, 1)
	go func() {
		_, err := Hash(secret)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Hash() после повреждённых хешей вернул ошибку: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Hash() заблокирован: повреждённые хеши заняли слоты семафора")
	}
}

func TestVerifyDoesNotTruncate(t *testing.T) {
	t.Parallel()

	secret := strings.Repeat("ж", MinLength)
	encoded, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}

	// Одинаковое число байт, но другое число символов, не должно совпасть.
	other := strings.Repeat("я", utf8.RuneCountInString(secret))
	ok, err := Verify(other, encoded)
	if err != nil {
		t.Fatalf("Verify() вернул ошибку: %v", err)
	}
	if ok {
		t.Fatal("Verify() подтвердил другой пароль")
	}
}
