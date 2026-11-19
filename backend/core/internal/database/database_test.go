package database

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOpenRejectsUnparseableDSN(t *testing.T) {
	t.Parallel()

	_, err := Open("postgres://user:local-only-secret@postgres:not-a-port/familyspace")
	if err == nil {
		t.Fatal("Open() принял строку подключения с некорректным портом")
	}
	if !strings.Contains(err.Error(), "CORE_DATABASE_DSN") {
		t.Fatalf("ошибка не называет параметр: %q", err)
	}
	for _, secret := range []string{"local-only-secret", "not-a-port", "postgres://"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ошибка раскрывает значение параметра %q: %q", secret, err)
		}
	}
}

func TestCheckUnavailableDatabase(t *testing.T) {
	t.Parallel()

	// Порт 1 на локальном хосте не слушает PostgreSQL; проверка должна
	// вернуть обезличенную ошибку, не раскрывая адрес и пароль.
	db, err := Open("postgres://user:local-only-secret@127.0.0.1:1/familyspace?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("Open() вернул ошибку: %v", err)
	}
	defer db.Close()

	err = db.Check(context.Background())
	if err == nil {
		t.Fatal("Check() подтвердил доступность несуществующей базы")
	}
	if err != ErrUnavailable {
		t.Fatalf("Check() вернул не обезличенную ошибку: %q", err)
	}
}

func TestCheckRespectsCanceledContext(t *testing.T) {
	t.Parallel()

	db, err := Open("postgres://user:local-only-secret@127.0.0.1:1/familyspace?sslmode=disable")
	if err != nil {
		t.Fatalf("Open() вернул ошибку: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	started := time.Now()
	if err := db.Check(ctx); err == nil {
		t.Fatal("Check() подтвердил доступность при отменённом контексте")
	}
	if elapsed := time.Since(started); elapsed > checkTimeout {
		t.Fatalf("проверка не ограничена контекстом: %s", elapsed)
	}
}
