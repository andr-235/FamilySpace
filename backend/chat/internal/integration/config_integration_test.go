//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/andr-235/familyspace/chat/internal/config"
)

// TestConfigReadsOnlyChatDatabaseDSN доказывает, что конфигурация Chat не
// зависит от CORE_DATABASE_DSN: параметр Core API не читается даже когда он
// присутствует в окружении. Затем проверенная строка подключения проверяется
// реальным соединением с базой Chat.
func TestConfigReadsOnlyChatDatabaseDSN(t *testing.T) {
	base := chatDSN(t)

	read := make(map[string]int, 2)
	getenv := func(name string) string {
		read[name]++
		switch name {
		case "CHAT_DATABASE_DSN":
			return base
		case "CORE_DATABASE_DSN":
			// Значение намеренно некорректное: если Chat его прочитает и
			// использует, проверка не пройдёт.
			return "postgres://wrong-role:wrong@wrong-host:5432/familyspace"
		default:
			return ""
		}
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatalf("конфигурация Chat не загрузилась: %v", err)
	}
	if read["CORE_DATABASE_DSN"] != 0 {
		t.Fatalf("конфигурация Chat прочитала CORE_DATABASE_DSN %d раз", read["CORE_DATABASE_DSN"])
	}
	if read["CHAT_DATABASE_DSN"] == 0 {
		t.Fatal("конфигурация Chat не прочитала CHAT_DATABASE_DSN")
	}
	t.Logf("прочитанные параметры: CHAT_DATABASE_DSN=%d, CORE_DATABASE_DSN=%d",
		read["CHAT_DATABASE_DSN"], read["CORE_DATABASE_DSN"])

	// Проверенная строка подключения действительно ведёт в базу Chat.
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	conn := connect(t, cfg.DatabaseDSN)
	requireChatRole(t, conn)

	var (
		database string
		role     string
	)
	if err := conn.QueryRow(ctx, "SELECT current_database(), current_user").Scan(&database, &role); err != nil {
		t.Fatalf("запрос к базе по проверенной конфигурации не выполнился: %s", sanitized(err, cfg.DatabaseDSN))
	}
	if database != chatDatabase || role != chatRole {
		t.Fatalf("подключение ведёт в базу %q ролью %q, ожидались %q и %q",
			database, role, chatDatabase, chatRole)
	}
}
