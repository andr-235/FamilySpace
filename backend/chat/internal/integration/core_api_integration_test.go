//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/chat/internal/migrate"
)

// coreState — снимок публичных ответов Core API до и после работы тестов Chat.
type coreState struct {
	Health string         `json:"health"`
	Info   infoDocument   `json:"info"`
	Ready  readyDocument  `json:"ready"`
	Status statusDocument `json:"status"`
}

type healthDocument struct {
	Status string `json:"status"`
}

// TestChatDatabaseWorkDoesNotAffectCoreAPI доказывает, что реальная работа
// тестов Chat с собственной базой (создание схемы, применение миграций, чтение
// служебной таблицы, удаление схемы) не меняет состояние Core API. Проверка идёт
// прямыми HTTP-запросами в сети Compose, а не через gateway.
func TestChatDatabaseWorkDoesNotAffectCoreAPI(t *testing.T) {
	coreURL := strings.TrimRight(strings.TrimSpace(os.Getenv(coreAPIURLParameter)), "/")
	if coreURL == "" {
		t.Fatalf("не задан %s: для проверки независимости сервисов нужен адрес Core API в сети Compose", coreAPIURLParameter)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	before := readCoreState(t, client, coreURL)
	t.Logf("Core API до работы Chat: health=%s status=%s checks=%+v", before.Health, before.Status.Status, before.Status.Checks)

	// Реальная работа с базой Chat в уникальной временной схеме.
	schema := newTestSchema(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn := connect(t, chatDSN(t))
	requireChatRole(t, conn)
	if err := migrate.Run(ctx, schema.dsn, migrationsDir(t), migrationLockTimeout, discardLogger()); err != nil {
		t.Fatalf("миграции Chat в тестовой схеме не применились: %s", sanitized(err, schema.dsn))
	}
	if tables := schemaTables(t, ctx, conn, schema.name); len(tables) != 1 || tables[0] != "goose_db_version" {
		t.Fatalf("в тестовой схеме Chat таблицы %v, ожидалась только goose_db_version", tables)
	}

	after := readCoreState(t, client, coreURL)
	t.Logf("Core API после работы Chat: health=%s status=%s checks=%+v", after.Health, after.Status.Status, after.Status.Checks)

	if !reflect.DeepEqual(before, after) {
		t.Fatalf("состояние Core API изменилось после работы тестов Chat: %+v → %+v", before, after)
	}
}

// readCoreState проверяет коды и содержимое служебных маршрутов Core API.
func readCoreState(t *testing.T, client *http.Client, baseURL string) coreState {
	t.Helper()

	var state coreState
	body := getWithStatus(t, client, baseURL+"/healthz", http.StatusOK)
	var health healthDocument
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatalf("тело Core API /healthz не является JSON: %v (%s)", err, body)
	}
	if health.Status != "ok" {
		t.Fatalf("Core API /healthz вернул %s", body)
	}
	state.Health = health.Status

	body = getWithStatus(t, client, baseURL+"/readyz", http.StatusOK)
	if err := json.Unmarshal(body, &state.Ready); err != nil {
		t.Fatalf("тело Core API /readyz не является JSON: %v (%s)", err, body)
	}
	if state.Ready.Status != "ok" {
		t.Fatalf("Core API /readyz вернул статус %q вместо ok: %s", state.Ready.Status, body)
	}
	assertChecksEqual(t, "Core API /readyz", state.Ready.Checks, map[string]string{"database": "ok", "storage": "ok"})

	body = getWithStatus(t, client, baseURL+"/v1/status", http.StatusOK)
	if err := json.Unmarshal(body, &state.Status); err != nil {
		t.Fatalf("тело Core API /v1/status не является JSON: %v (%s)", err, body)
	}
	if state.Status.Service != "core-api" || state.Status.Status != "ok" {
		t.Fatalf("Core API /v1/status вернул сервис %q и статус %q: %s",
			state.Status.Service, state.Status.Status, body)
	}
	assertChecksEqual(t, "Core API /v1/status", state.Status.Checks, map[string]string{"database": "ok", "storage": "ok"})

	body = getWithStatus(t, client, baseURL+"/v1/info", http.StatusOK)
	if err := json.Unmarshal(body, &state.Info); err != nil {
		t.Fatalf("тело Core API /v1/info не является JSON: %v (%s)", err, body)
	}
	if state.Info.Service != "core-api" {
		t.Fatalf("Core API /v1/info вернул сервис %q: %s", state.Info.Service, body)
	}
	return state
}

func assertChecksEqual(t *testing.T, label string, checks []checkState, want map[string]string) {
	t.Helper()
	if len(checks) != len(want) {
		t.Fatalf("%s: получено %d проверок, ожидалось %d: %+v", label, len(checks), len(want), checks)
	}
	for _, check := range checks {
		expected, ok := want[check.Name]
		if !ok {
			t.Fatalf("%s: неожиданная проверка %q: %+v", label, check.Name, checks)
		}
		if check.State != expected {
			t.Fatalf("%s: проверка %s в состоянии %q, ожидалось %q", label, check.Name, check.State, expected)
		}
	}
}
