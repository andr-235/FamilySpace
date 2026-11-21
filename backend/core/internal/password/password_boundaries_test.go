package password

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestHashLengthBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "11 символов отклоняются", value: strings.Repeat("a", 11), wantErr: true},
		{name: "12 символов принимаются", value: strings.Repeat("a", 12)},
		{name: "1024 символа принимаются", value: strings.Repeat("a", 1024)},
		{name: "1025 символов отклоняются", value: strings.Repeat("a", 1025), wantErr: true},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			encoded, err := Hash(test.value)
			if test.wantErr {
				if err == nil {
					t.Fatal("Hash() принял пароль вне допустимой длины")
				}
				if strings.Contains(err.Error(), test.value) {
					t.Fatal("ошибка раскрывает пароль")
				}
				return
			}
			if err != nil {
				t.Fatalf("Hash() отклонил допустимый пароль: %v", err)
			}
			ok, err := Verify(test.value, encoded)
			if err != nil || !ok {
				t.Fatalf("Verify() не подтвердил допустимый пароль: ok=%t err=%v", ok, err)
			}
		})
	}
}

func TestUnicodePasswordAndRuneLength(t *testing.T) {
	t.Parallel()

	// Двенадцать кириллических символов — это 24 байта, но 12 символов.
	secret := strings.Repeat("я", 12)
	if utf8.RuneCountInString(secret) != 12 {
		t.Fatalf("подготовлено %d символов", utf8.RuneCountInString(secret))
	}
	encoded, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() отклонил Unicode-пароль: %v", err)
	}
	ok, err := Verify(secret, encoded)
	if err != nil || !ok {
		t.Fatalf("Verify() не подтвердил Unicode-пароль: ok=%t err=%v", ok, err)
	}
}

func TestPasswordSpacesAreNotTrimmed(t *testing.T) {
	t.Parallel()

	secret := "  correct horse  "
	encoded, err := Hash(secret)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}

	ok, err := Verify(secret, encoded)
	if err != nil || !ok {
		t.Fatalf("Verify() не подтвердил пароль с пробелами: ok=%t err=%v", ok, err)
	}

	ok, err = Verify(strings.TrimSpace(secret), encoded)
	if err != nil {
		t.Fatalf("Verify() вернул ошибку для пароля без пробелов: %v", err)
	}
	if ok {
		t.Fatal("пробелы по краям были обрезаны при проверке")
	}
}

func TestPasswordIsNotNormalized(t *testing.T) {
	t.Parallel()

	nfc := strings.Repeat("é", 12)
	nfd := strings.Repeat("e\u0301", 12)
	if nfc == nfd {
		t.Fatal("тестовые формы Unicode совпали")
	}

	encoded, err := Hash(nfc)
	if err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}
	ok, err := Verify(nfd, encoded)
	if err != nil {
		t.Fatalf("Verify() вернул ошибку: %v", err)
	}
	if ok {
		t.Fatal("пароль был нормализован Unicode")
	}
}

func TestHashLimitsConcurrentOperations(t *testing.T) {
	secret := "parallel hashing password"

	singleStart := time.Now()
	if _, err := Hash(secret); err != nil {
		t.Fatalf("Hash() вернул ошибку: %v", err)
	}
	single := time.Since(singleStart)

	const workers = 4
	begin := make(chan struct{})
	done := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-begin
			_, err := Hash(secret)
			done <- err
		}()
	}

	start := time.Now()
	close(begin)

	maxActive := 0
	remaining := workers
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for remaining > 0 {
		if active := len(parallelSlots); active > maxActive {
			maxActive = active
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("параллельный Hash() вернул ошибку: %v", err)
			}
			remaining--
		case <-timer.C:
			t.Fatal("параллельные хеширования не завершились")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	elapsed := time.Since(start)

	if maxActive != maxParallel {
		t.Fatalf("одновременных хеширований наблюдалось %d, ожидалось %d", maxActive, maxParallel)
	}
	if elapsed < single {
		t.Fatalf("четыре хеширования заняли %s меньше одного хеша %s: сериализация не работает",
			elapsed, single)
	}
}
