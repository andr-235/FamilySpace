//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/chat/internal/database"
	"github.com/andr-235/familyspace/chat/internal/health"
	"github.com/andr-235/familyspace/chat/internal/httpapi"
)

const (
	// readyPollInterval — шаг ограниченного polling при переходах готовности.
	readyPollInterval = 25 * time.Millisecond
	// readyDeadline ограничивает ожидание каждого перехода.
	readyDeadline = 15 * time.Second
)

// checkState — одна проверка в ответе /readyz и /v1/status.
type checkState struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

type readyDocument struct {
	Status string       `json:"status"`
	Checks []checkState `json:"checks"`
}

type statusDocument struct {
	Service string       `json:"service"`
	Version string       `json:"version"`
	Status  string       `json:"status"`
	Checks  []checkState `json:"checks"`
}

type infoDocument struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// TestReadinessTracksRealPostgresAvailability проверяет матрицу готовности Chat
// на одном экземпляре обработчика и одного пула соединений: недоступная база,
// доступная, повторно недоступная и восстановленная. Между переходами процесс
// не перезапускается.
func TestReadinessTracksRealPostgresAvailability(t *testing.T) {
	base := chatDSN(t)

	guard := connect(t, base)
	requireChatRole(t, guard)

	relay := newTCPRelay(t, dsnAddress(t, base))
	relayURL := dsnURL(t, base)
	relayURL.Host = relay.address()
	relayDSN := relayURL.String()

	// База недоступна до первой проверки: пул создаётся без установки соединения.
	relay.pause()

	db, err := database.Open(relayDSN)
	if err != nil {
		t.Fatalf("database.Open() отклонил корректную строку подключения: %s", sanitized(err, relayDSN))
	}
	t.Cleanup(db.Close)

	logs := &syncBuffer{}
	server := httptest.NewServer(httpapi.NewHandler(httpapi.Deps{
		Info:    httpapi.Info{Service: "chat", Version: "integration", Commit: "test"},
		Checker: health.NewChecker(health.Check{Name: "database", Probe: db.Check}),
		Logger:  slog.New(slog.NewJSONHandler(logs, nil)),
	}))
	t.Cleanup(server.Close)

	client := &http.Client{Timeout: 10 * time.Second}
	readyURL := server.URL + "/readyz"
	statusURL := server.URL + "/v1/status"
	healthURL := server.URL + "/healthz"
	infoURL := server.URL + "/v1/info"

	bodies := make([]string, 0, 12)
	record := func(body []byte) []byte {
		bodies = append(bodies, string(body))
		return body
	}

	// 1. PostgreSQL недоступна: /healthz и /v1/info не зависят от базы.
	body, elapsed := waitForHTTPStatus(t, client, readyURL, http.StatusServiceUnavailable)
	t.Logf("недоступная база: /readyz 503 через %s: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusDegraded, health.CheckFailed)

	body = record(getWithStatus(t, client, statusURL, http.StatusServiceUnavailable))
	assertStatusDocument(t, body, health.StatusDegraded, health.CheckFailed)

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz при недоступной базе вернул %s", body)
	}
	body = record(getWithStatus(t, client, infoURL, http.StatusOK))
	assertInfoDocument(t, body)

	// 2. PostgreSQL доступна: тот же пул и тот же обработчик.
	relay.resume()
	body, elapsed = waitForHTTPStatus(t, client, readyURL, http.StatusOK)
	t.Logf("доступная база: /readyz 200 через %s после восстановления: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusOK, health.CheckOK)

	body = record(getWithStatus(t, client, statusURL, http.StatusOK))
	assertStatusDocument(t, body, health.StatusOK, health.CheckOK)

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz при доступной базе вернул %s", body)
	}
	body = record(getWithStatus(t, client, infoURL, http.StatusOK))
	assertInfoDocument(t, body)

	// Реальная SQL-проверка через тот же прокси: отвечает база Chat, а не заглушка.
	queryCtx, queryCancel := context.WithTimeout(context.Background(), 10*time.Second)
	queryConn, err := pgx.Connect(queryCtx, relayDSN)
	if err != nil {
		queryCancel()
		t.Fatalf("не удалось подключиться к PostgreSQL через тестовый прокси: %s", sanitized(err, relayDSN))
	}
	var (
		databaseName string
		roleName     string
	)
	if err := queryConn.QueryRow(queryCtx, "SELECT current_database(), current_user").Scan(&databaseName, &roleName); err != nil {
		queryCancel()
		_ = queryConn.Close(context.Background())
		t.Fatalf("SQL-запрос через тестовый прокси не выполнился: %s", sanitized(err, relayDSN))
	}
	_ = queryConn.Close(queryCtx)
	queryCancel()
	if databaseName != chatDatabase || roleName != chatRole {
		t.Fatalf("SQL через прокси вернул базу %q и роль %q, ожидались %q и %q",
			databaseName, roleName, chatDatabase, chatRole)
	}
	t.Logf("SQL через прокси: current_database=%s current_user=%s", databaseName, roleName)

	// 3. PostgreSQL снова недоступна: активное соединение разрывается.
	relay.pause()
	body, elapsed = waitForHTTPStatus(t, client, readyURL, http.StatusServiceUnavailable)
	t.Logf("база снова недоступна: /readyz 503 через %s: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusDegraded, health.CheckFailed)

	body = record(getWithStatus(t, client, statusURL, http.StatusServiceUnavailable))
	assertStatusDocument(t, body, health.StatusDegraded, health.CheckFailed)

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz при повторно недоступной базе вернул %s", body)
	}
	body = record(getWithStatus(t, client, infoURL, http.StatusOK))
	assertInfoDocument(t, body)

	// 4. Восстановление после повторного отказа: тот же процесс, тот же пул.
	relay.resume()
	body, elapsed = waitForHTTPStatus(t, client, readyURL, http.StatusOK)
	t.Logf("после повторного восстановления: /readyz 200 через %s: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusOK, health.CheckOK)

	body = record(getWithStatus(t, client, statusURL, http.StatusOK))
	assertStatusDocument(t, body, health.StatusOK, health.CheckOK)

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz после восстановления вернул %s", body)
	}
	body = record(getWithStatus(t, client, infoURL, http.StatusOK))
	assertInfoDocument(t, body)

	// Ни одно тело ответа и журнал не раскрывают строку подключения или пароль.
	for _, responseBody := range bodies {
		assertNoSecrets(t, "тело HTTP-ответа", responseBody, relayDSN)
	}
	assertNoSecrets(t, "журнал HTTP-сервера", logs.String(), relayDSN)
}

// waitForHTTPStatus выполняет ограниченный polling до получения нужного кода.
func waitForHTTPStatus(t *testing.T, client *http.Client, url string, want int) ([]byte, time.Duration) {
	t.Helper()
	started := time.Now()
	deadline := started.Add(readyDeadline)

	var (
		lastCode int
		lastBody []byte
		lastErr  error
	)
	for {
		requestCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			t.Fatalf("не удалось подготовить запрос к %s: %v", url, err)
		}
		response, err := client.Do(request)
		if err != nil {
			lastErr = err
		} else {
			body, readErr := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if readErr == nil {
				if response.StatusCode == want {
					cancel()
					return body, time.Since(started)
				}
				lastCode, lastBody, lastErr = response.StatusCode, body, nil
			} else {
				lastErr = readErr
			}
		}
		cancel()

		if time.Now().After(deadline) {
			t.Fatalf("%s не перешёл в код %d за %s: последний код %d, ошибка %v, тело %s",
				url, want, readyDeadline, lastCode, lastErr, lastBody)
		}
		time.Sleep(readyPollInterval)
	}
}

func getWithStatus(t *testing.T, client *http.Client, url string, want int) []byte {
	t.Helper()
	response, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() {
		_ = response.Body.Close()
	}()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("GET %s: чтение тела: %v", url, err)
	}
	if response.StatusCode != want {
		t.Fatalf("GET %s вернул %d, ожидался %d: %s", url, response.StatusCode, want, body)
	}
	return body
}

func decodeReady(t *testing.T, body []byte) readyDocument {
	t.Helper()
	var document readyDocument
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("тело /readyz не является JSON: %v (%s)", err, body)
	}
	return document
}

func decodeStatus(t *testing.T, body []byte) statusDocument {
	t.Helper()
	var document statusDocument
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("тело /v1/status не является JSON: %v (%s)", err, body)
	}
	return document
}

// assertReadyDocument проверяет итоговое состояние и ровно одну проверку
// database. Состояние not_integrated в рабочем Chat недопустимо.
func assertReadyDocument(t *testing.T, body []byte, status, databaseState string) {
	t.Helper()
	document := decodeReady(t, body)
	if document.Status != status {
		t.Fatalf("/readyz вернул статус %q, ожидался %q: %s", document.Status, status, body)
	}
	assertDatabaseCheck(t, document.Checks, databaseState)
}

func assertStatusDocument(t *testing.T, body []byte, status, databaseState string) {
	t.Helper()
	document := decodeStatus(t, body)
	if document.Service != "chat" {
		t.Fatalf("/v1/status вернул сервис %q, ожидался chat", document.Service)
	}
	if document.Status != status {
		t.Fatalf("/v1/status вернул статус %q, ожидался %q: %s", document.Status, status, body)
	}
	assertDatabaseCheck(t, document.Checks, databaseState)
}

func assertDatabaseCheck(t *testing.T, checks []checkState, want string) {
	t.Helper()
	if len(checks) != 1 {
		t.Fatalf("получено %d проверок, ожидалась только database: %+v", len(checks), checks)
	}
	check := checks[0]
	if check.Name != "database" {
		t.Fatalf("проверка называется %q, ожидалась database: %+v", check.Name, checks)
	}
	if check.State == health.CheckNotIntegrated {
		t.Fatalf("проверка database в состоянии not_integrated — рабочая сборка Chat не готова: %+v", check)
	}
	if check.State != want {
		t.Fatalf("проверка database в состоянии %q, ожидалось %q: %+v", check.State, want, checks)
	}
	if want == health.CheckFailed && check.Detail == "" {
		t.Fatal("при отказе базы проверка database не сообщает безопасную причину")
	}
	if want == health.CheckOK && check.Detail != "" {
		t.Fatalf("при успехе проверка database содержит лишнюю деталь: %q", check.Detail)
	}
}

func assertInfoDocument(t *testing.T, body []byte) {
	t.Helper()
	var document infoDocument
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("тело /v1/info не является JSON: %v (%s)", err, body)
	}
	if document.Service != "chat" {
		t.Fatalf("/v1/info вернул сервис %q, ожидался chat", document.Service)
	}
	if document.Version == "" || document.Commit == "" {
		t.Fatalf("/v1/info не содержит версии или коммита: %s", body)
	}
}

func isAlive(t *testing.T, body []byte) bool {
	t.Helper()
	var document map[string]string
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatalf("тело /healthz не является JSON: %v (%s)", err, body)
	}
	return document["status"] == health.StatusOK
}
