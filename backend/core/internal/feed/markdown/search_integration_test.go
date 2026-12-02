//go:build integration

package markdown

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	feedtext "github.com/andr-235/familyspace/core/internal/feed/text"
	"github.com/jackc/pgx/v5"
)

// TestSearchTextWithPostgres проверяет проекцию на реальном PostgreSQL без
// доменных таблиц и миграций Family Feed: search_text передаётся параметром в
// to_tsvector и ищется через websearch_to_tsquery.
func TestSearchTextWithPostgres(t *testing.T) {
	conn := postgresConnection(t)

	source := "**Семейный отпуск**\n\n- Поездка на море\n- ++Купить билеты++\n\n[Наш маршрут](https://example.com/private-path)"
	result, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("обработка текста: %v", err)
	}
	if strings.Contains(result.SearchText, "private-path") || strings.Contains(result.SearchText, "https://") {
		t.Fatalf("скрытый URL попал в search_text: %q", result.SearchText)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var vector string
	if err := conn.QueryRow(ctx, `SELECT to_tsvector('russian', $1)::text`, result.SearchText).Scan(&vector); err != nil {
		t.Fatalf("to_tsvector: %v", err)
	}
	if vector == "" {
		t.Fatal("to_tsvector вернул пустой вектор")
	}

	cases := []struct {
		query string
		want  bool
	}{
		{"отпуск", true},
		{"отпуске", true}, // русская морфология: другая падежная форма
		{"билеты", true},
		{"маршрут", true},
		{"private-path", false},
		{"example.com", false},
	}
	for _, test := range cases {
		var matched bool
		err := conn.QueryRow(ctx,
			`SELECT to_tsvector('russian', $1) @@ websearch_to_tsquery('russian', $2)`,
			result.SearchText, test.query,
		).Scan(&matched)
		if err != nil {
			t.Fatalf("поиск %q: %v", test.query, err)
		}
		if matched != test.want {
			t.Fatalf("поиск %q = %v, ожидалось %v; search_text=%q", test.query, matched, test.want, result.SearchText)
		}
	}
}

// TestAutolinkAddressNotIndexed подтверждает на реальном PostgreSQL, что адрес
// автоматической ссылки не попадает в search_text и не находится поиском, хотя
// ссылка безопасно отображается в HTML.
func TestAutolinkAddressNotIndexed(t *testing.T) {
	conn := postgresConnection(t)

	source := "Семья <https://example.com/autolink-secret> вместе"
	result, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("обработка текста: %v", err)
	}
	if strings.Contains(result.SearchText, "example.com") || strings.Contains(result.SearchText, "autolink-secret") {
		t.Fatalf("адрес autolink попал в search_text: %q", result.SearchText)
	}
	if !strings.Contains(result.HTML, `href="https://example.com/autolink-secret"`) {
		t.Fatalf("autolink не отображён в HTML: %q", result.HTML)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cases := []struct {
		query string
		want  bool
	}{
		{"семья", true},
		{"вместе", true},
		{"autolink", false},
		{"secret", false},
		{"example", false},
		{"example.com", false},
	}
	for _, test := range cases {
		var matched bool
		err := conn.QueryRow(ctx,
			`SELECT to_tsvector('russian', $1) @@ websearch_to_tsquery('russian', $2)`,
			result.SearchText, test.query,
		).Scan(&matched)
		if err != nil {
			t.Fatalf("поиск %q: %v", test.query, err)
		}
		if matched != test.want {
			t.Fatalf("поиск %q = %v, ожидалось %v; search_text=%q", test.query, matched, test.want, result.SearchText)
		}
	}
}

func postgresConnection(t *testing.T) *pgx.Conn {
	t.Helper()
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
	return conn
}
