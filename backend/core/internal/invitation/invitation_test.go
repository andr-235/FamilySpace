package invitation

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("источник недоступен")
}

func testToken(t *testing.T) string {
	t.Helper()
	token, err := newTokenFrom(bytes.NewReader(make([]byte, TokenBytes)))
	if err != nil {
		t.Fatalf("newTokenFrom() вернул ошибку: %v", err)
	}
	return token
}

func TestTTLIsExactly48Hours(t *testing.T) {
	t.Parallel()

	if TTL != 48*time.Hour {
		t.Fatalf("TTL = %s, ожидалось ровно 48 часов", TTL)
	}
}

func TestNewTokenContains256Bits(t *testing.T) {
	t.Parallel()

	seen := make(map[string]struct{}, 100)
	for index := 0; index < 100; index++ {
		token, err := newToken()
		if err != nil {
			t.Fatalf("newToken() вернул ошибку: %v", err)
		}
		if len(token) != TokenLength {
			t.Fatalf("длина токена = %d, ожидалось %d", len(token), TokenLength)
		}
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			t.Fatalf("токен не является base64url: %v", err)
		}
		if len(decoded) != TokenBytes {
			t.Fatalf("токен содержит %d байт, ожидалось %d", len(decoded), TokenBytes)
		}
		if _, ok := seen[token]; ok {
			t.Fatal("сгенерирован повторяющийся токен")
		}
		seen[token] = struct{}{}
	}
}

func TestNewTokenRejectsRandomSourceFailure(t *testing.T) {
	t.Parallel()

	if _, err := newTokenFrom(failingReader{}); err == nil {
		t.Fatal("отказ источника случайных чисел не вернул ошибку")
	}
}

func TestHashToken(t *testing.T) {
	t.Parallel()

	token := testToken(t)
	hash, ok := HashToken(token)
	if !ok {
		t.Fatal("допустимый токен отклонён")
	}
	want := sha256.Sum256([]byte(token))
	if !bytes.Equal(hash, want[:]) {
		t.Fatal("хеш не совпадает с SHA-256 токена")
	}

	invalid := []string{
		"",
		"короткий",
		token[:TokenLength-1],
		token + "A",
		"!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!",
	}
	for _, value := range invalid {
		if _, ok := HashToken(value); ok {
			t.Fatalf("недопустимый токен %q принят", value)
		}
	}
}

func TestNormalize(t *testing.T) {
	t.Parallel()

	token := testToken(t)
	activation, err := Normalize(token, "  New.Member ", "  Новый участник  ", "correct horse battery staple")
	if err != nil {
		t.Fatalf("Normalize() вернул ошибку: %v", err)
	}
	if activation.Login != "new.member" {
		t.Fatalf("логин = %q, ожидался нормализованный", activation.Login)
	}
	if activation.DisplayName != "Новый участник" {
		t.Fatalf("имя = %q, ожидалось обрезанное", activation.DisplayName)
	}
	if activation.Password != "correct horse battery staple" {
		t.Fatal("пароль был изменён при нормализации")
	}
	if !bytes.Equal(activation.TokenHash, mustHash(t, token)) {
		t.Fatal("хеш токена не совпадает")
	}
}

func TestNormalizeRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	token := testToken(t)
	tests := []struct {
		name        string
		token       string
		login       string
		displayName string
		password    string
	}{
		{name: "неверный формат токена", token: "short", login: "member", displayName: "Участник", password: "correct horse battery staple"},
		{name: "неверный логин", token: token, login: "a", displayName: "Участник", password: "correct horse battery staple"},
		{name: "пустое имя", token: token, login: "member", displayName: "   ", password: "correct horse battery staple"},
		{name: "управляющий символ в имени", token: token, login: "member", displayName: "Участник\x00", password: "correct horse battery staple"},
		{name: "короткий пароль", token: token, login: "member", displayName: "Участник", password: "short"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Normalize(test.token, test.login, test.displayName, test.password); err == nil {
				t.Fatal("недопустимые данные приняты")
			}
		})
	}
}

func mustHash(t *testing.T, token string) []byte {
	t.Helper()
	hash, ok := HashToken(token)
	if !ok {
		t.Fatal("тестовый токен не прошёл проверку формата")
	}
	return hash
}
