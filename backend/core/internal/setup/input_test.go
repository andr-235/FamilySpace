package setup

import (
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	t.Parallel()

	secret := "valid password 12+"

	tests := []struct {
		name        string
		login       string
		displayName string
		password    string
		wantLogin   string
		wantName    string
		wantErr     bool
	}{
		{
			name:        "обычные данные",
			login:       "Owner",
			displayName: "  Владелец  ",
			password:    secret,
			wantLogin:   "owner",
			wantName:    "Владелец",
		},
		{
			name:        "допустимые символы логина",
			login:       "a.b_c-d_1",
			displayName: "Имя",
			password:    secret,
			wantLogin:   "a.b_c-d_1",
			wantName:    "Имя",
		},
		{name: "короткий логин", login: "ab", displayName: "Имя", password: secret, wantErr: true},
		{name: "длинный логин", login: strings.Repeat("a", 65), displayName: "Имя", password: secret, wantErr: true},
		{name: "кириллица в логине", login: "владелец", displayName: "Имя", password: secret, wantErr: true},
		{name: "пробел внутри логина", login: "own er", displayName: "Имя", password: secret, wantErr: true},
		{name: "пустое имя", login: "owner", displayName: "   ", password: secret, wantErr: true},
		{name: "управляющий символ", login: "owner", displayName: "Имя\x00", password: secret, wantErr: true},
		{name: "имя длиннее 100", login: "owner", displayName: strings.Repeat("я", 101), password: secret, wantErr: true},
		{name: "пароль короче 12", login: "owner", displayName: "Имя", password: "short", wantErr: true},
		{name: "пароль длиннее 1024", login: "owner", displayName: "Имя", password: strings.Repeat("a", 1025), wantErr: true},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			input, err := Normalize(test.login, test.displayName, test.password)
			if test.wantErr {
				if err == nil {
					t.Fatal("Normalize() принял недопустимые данные")
				}
				return
			}
			if err != nil {
				t.Fatalf("Normalize() отклонил допустимые данные: %v", err)
			}
			if input.Login != test.wantLogin {
				t.Fatalf("логин = %q, ожидался %q", input.Login, test.wantLogin)
			}
			if input.DisplayName != test.wantName {
				t.Fatalf("имя = %q, ожидалось %q", input.DisplayName, test.wantName)
			}
			if input.Password != test.password {
				t.Fatal("пароль изменён при нормализации")
			}
		})
	}
}

func TestNormalizeKeepsPasswordBytes(t *testing.T) {
	t.Parallel()

	secret := "  password with spaces  "
	input, err := Normalize("owner", "Имя", secret)
	if err != nil {
		t.Fatalf("Normalize() вернул ошибку: %v", err)
	}
	if input.Password != secret {
		t.Fatal("пароль обрезан или нормализован")
	}
}
