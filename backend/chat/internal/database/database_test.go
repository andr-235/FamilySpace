package database

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOpenRejectsUnparseableDSN(t *testing.T) {
	t.Parallel()

	_, err := Open("postgres://user:local-only-secret@postgres:not-a-port/familyspace_chat")
	if err == nil {
		t.Fatal("Open() принял строку подключения с некорректным портом")
	}
	if !strings.Contains(err.Error(), "CHAT_DATABASE_DSN") {
		t.Fatalf("ошибка не называет параметр: %q", err)
	}
	for _, secret := range []string{"local-only-secret", "not-a-port", "postgres://"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ошибка раскрывает значение параметра %q: %q", secret, err)
		}
	}
}

// TestOpenWithoutConnection проверяет, что пул создаётся без сетевого вызова:
// недоступная база не мешает созданию, а освобождение пула безопасно.
func TestOpenWithoutConnection(t *testing.T) {
	t.Parallel()

	db, err := Open("postgres://user:local-only-secret@127.0.0.1:1/familyspace_chat?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("Open() вернул ошибку при корректной строке подключения: %v", err)
	}
	if db.pool == nil {
		t.Fatal("Open() вернул пул без соединения")
	}
	db.Close()
}

func TestCheckUnavailableDatabase(t *testing.T) {
	t.Parallel()

	// Порт 1 на локальном хосте не слушает PostgreSQL; проверка должна
	// вернуть обезличенную ошибку, не раскрывая адрес и пароль.
	db, err := Open("postgres://user:local-only-secret@127.0.0.1:1/familyspace_chat?sslmode=disable&connect_timeout=1")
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
	for _, secret := range []string{"local-only-secret", "127.0.0.1", "familyspace_chat"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ошибка раскрывает %q: %q", secret, err)
		}
	}
}

func TestCheckRespectsCanceledContext(t *testing.T) {
	t.Parallel()

	db, err := Open("postgres://user:local-only-secret@127.0.0.1:1/familyspace_chat?sslmode=disable")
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

// TestCheckHasTimeout проверяет, что проверка ограничена сверху даже при
// недоступном адресе без быстрого отказа соединения.
func TestCheckHasTimeout(t *testing.T) {
	t.Parallel()

	// Неприсвоенный адрес TEST-NET-1: соединение не устанавливается быстро,
	// поэтому должна сработать внутренняя граница проверки.
	db, err := Open("postgres://user:local-only-secret@192.0.2.1:5432/familyspace_chat?sslmode=disable")
	if err != nil {
		t.Fatalf("Open() вернул ошибку: %v", err)
	}
	defer db.Close()

	started := time.Now()
	if err := db.Check(context.Background()); err == nil {
		t.Fatal("Check() подтвердил доступность недоступной базы")
	}
	if elapsed := time.Since(started); elapsed > checkTimeout+time.Second {
		t.Fatalf("проверка длилась %s, ожидался предел около %s", elapsed, checkTimeout)
	}
}
