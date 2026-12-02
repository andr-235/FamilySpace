//go:build integration

package feedtext

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	"github.com/jackc/pgx/v5"
)

// TestPostgresRejectsNULAndAcceptsValidatedText подтверждает на реальной
// изолированной PostgreSQL: U+0000 несовместим с text, серверная валидация
// отклоняет его до записи, а допустимый текст после Validate сохраняется и
// индексируется без изменений.
func TestPostgresRejectsNULAndAcceptsValidatedText(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("FEED_SEARCH_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("CORE_DATABASE_DSN"))
	}
	if dsn == "" {
		t.Fatal("не задан FEED_SEARCH_DSN или CORE_DATABASE_DSN")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("подключение к PostgreSQL не удалось (DSN не выводится)")
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = conn.Close(closeCtx)
	})

	for _, input := range []string{"\x00", "а\x00б", "\x00а", "а\x00"} {
		if _, _, err := Validate(input, Post); err == nil || errorCode(t, err) != feederr.InvalidUTF8 {
			t.Fatalf("Validate(%q): ошибка = %v, ожидался invalid_utf8", input, err)
		}
	}

	var value string
	if err := conn.QueryRow(ctx, "SELECT chr(0)").Scan(&value); err == nil {
		t.Fatalf("PostgreSQL принял chr(0): %q", value)
	} else {
		t.Logf("PostgreSQL отклонил chr(0): %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT E'а\000б'::text`).Scan(&value); err == nil {
		t.Fatalf("PostgreSQL принял E'\\000': %q", value)
	} else {
		t.Logf("PostgreSQL отклонил E'\\000': %v", err)
	}

	input := "  Семья 👨‍👩‍👧‍👦\r\nвторая строка  "
	normalized, count, err := Validate(input, Post)
	if err != nil {
		t.Fatalf("допустимый текст отклонён: %v", err)
	}
	if count != len([]rune(normalized)) {
		t.Fatalf("count = %d, ожидалось %d", count, len([]rune(normalized)))
	}

	var roundTrip string
	if err := conn.QueryRow(ctx, `SELECT $1::text`, normalized).Scan(&roundTrip); err != nil {
		t.Fatalf("запись допустимого текста: %v", err)
	}
	if roundTrip != normalized {
		t.Fatalf("текст изменён PostgreSQL: %q → %q", normalized, roundTrip)
	}

	var vector string
	if err := conn.QueryRow(ctx, `SELECT to_tsvector('russian', $1)::text`, roundTrip).Scan(&vector); err != nil {
		t.Fatalf("to_tsvector: %v", err)
	}
	if vector == "" {
		t.Fatal("to_tsvector вернул пустой вектор")
	}
}
