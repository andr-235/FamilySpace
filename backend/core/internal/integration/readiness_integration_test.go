//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/andr-235/familyspace/core/internal/database"
	"github.com/andr-235/familyspace/core/internal/health"
	"github.com/andr-235/familyspace/core/internal/httpapi"
)

const (
	// readyPollInterval — шаг ограниченного polling при переходах готовности.
	readyPollInterval = 25 * time.Millisecond
	// readyDeadline ограничивает ожидание каждого перехода.
	readyDeadline = 15 * time.Second
)

// tcpRelay — прозрачный TCP-прокси между тестом и настоящей PostgreSQL.
//
// Реле не формирует ни одного ответа PostgreSQL: при открытом канале байты
// передаются без изменений, при закрытом новые соединения принимаются и сразу
// разрываются, а активные закрываются. Поэтому недоступность базы — реальная
// транспортная ошибка, а не заглушка проверки.
type tcpRelay struct {
	listener net.Listener
	upstream string

	mu     sync.Mutex
	paused bool
	closed bool
	pairs  map[*relayPair]struct{}
}

type relayPair struct {
	client   net.Conn
	upstream net.Conn
}

func newTCPRelay(t *testing.T, upstream string) *tcpRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("не удалось открыть тестовый TCP-прокси: %v", err)
	}
	relay := &tcpRelay{
		listener: listener,
		upstream: upstream,
		pairs:    make(map[*relayPair]struct{}),
	}
	go relay.serve()
	t.Cleanup(relay.close)
	return relay
}

func (r *tcpRelay) address() string {
	return r.listener.Addr().String()
}

func (r *tcpRelay) serve() {
	for {
		client, err := r.listener.Accept()
		if err != nil {
			return
		}
		r.mu.Lock()
		blocked := r.paused || r.closed
		r.mu.Unlock()
		if blocked {
			_ = client.Close()
			continue
		}
		go r.bridge(client)
	}
}

func (r *tcpRelay) bridge(client net.Conn) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	upstream, err := dialer.Dial("tcp", r.upstream)
	if err != nil {
		_ = client.Close()
		return
	}

	pair := &relayPair{client: client, upstream: upstream}
	r.mu.Lock()
	if r.paused || r.closed {
		r.mu.Unlock()
		pair.close()
		return
	}
	r.pairs[pair] = struct{}{}
	r.mu.Unlock()

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, client)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		done <- struct{}{}
	}()
	<-done
	pair.close()
	<-done

	r.mu.Lock()
	delete(r.pairs, pair)
	r.mu.Unlock()
}

// pause разрывает активные соединения и блокирует новые.
func (r *tcpRelay) pause() {
	r.mu.Lock()
	r.paused = true
	pairs := make([]*relayPair, 0, len(r.pairs))
	for pair := range r.pairs {
		pairs = append(pairs, pair)
	}
	r.mu.Unlock()

	for _, pair := range pairs {
		pair.close()
	}
}

// resume возобновляет передачу байтов к настоящей PostgreSQL.
func (r *tcpRelay) resume() {
	r.mu.Lock()
	r.paused = false
	r.mu.Unlock()
}

func (r *tcpRelay) close() {
	r.mu.Lock()
	r.closed = true
	pairs := make([]*relayPair, 0, len(r.pairs))
	for pair := range r.pairs {
		pairs = append(pairs, pair)
	}
	r.mu.Unlock()

	_ = r.listener.Close()
	for _, pair := range pairs {
		pair.close()
	}
}

func (p *relayPair) close() {
	_ = p.client.Close()
	_ = p.upstream.Close()
}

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

// TestReadinessTracksRealPostgresAvailability проверяет переходы 503→200→503 на
// одном экземпляре обработчика и одного пула соединений.
func TestReadinessTracksRealPostgresAvailability(t *testing.T) {
	base := coreDSN(t)

	guard := connect(t, base)
	requireCoreRole(t, guard)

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
		Info: httpapi.Info{Service: "core-api", Version: "integration", Commit: "test"},
		Checker: health.NewChecker(
			health.Check{Name: "database", Probe: db.Check},
			health.Pending("storage"),
		),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}))
	t.Cleanup(server.Close)

	client := &http.Client{Timeout: 10 * time.Second}
	readyURL := server.URL + "/readyz"
	statusURL := server.URL + "/v1/status"
	healthURL := server.URL + "/healthz"

	bodies := make([]string, 0, 6)
	record := func(body []byte) []byte {
		bodies = append(bodies, string(body))
		return body
	}

	// 1. PostgreSQL недоступен.
	body, elapsed := waitForHTTPStatus(t, client, readyURL, http.StatusServiceUnavailable)
	t.Logf("недоступная база: /readyz 503 через %s: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusDegraded, map[string]string{
		"database": health.CheckFailed,
		"storage":  health.CheckNotIntegrated,
	})

	body = record(getWithStatus(t, client, statusURL, http.StatusServiceUnavailable))
	assertStatusDocument(t, body, health.StatusDegraded, map[string]string{
		"database": health.CheckFailed,
		"storage":  health.CheckNotIntegrated,
	})

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz при недоступной базе вернул %s", body)
	}

	// 2. PostgreSQL снова доступен: тот же пул и тот же обработчик.
	relay.resume()
	body, elapsed = waitForHTTPStatus(t, client, readyURL, http.StatusOK)
	t.Logf("доступная база: /readyz 200 через %s после восстановления: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusOK, map[string]string{
		"database": health.CheckOK,
		"storage":  health.CheckNotIntegrated,
	})

	body = record(getWithStatus(t, client, statusURL, http.StatusOK))
	assertStatusDocument(t, body, health.StatusOK, map[string]string{
		"database": health.CheckOK,
		"storage":  health.CheckNotIntegrated,
	})

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz при доступной базе вернул %s", body)
	}

	// Реальная SQL-проверка через тот же прокси: база отвечает, а не заглушка.
	queryCtx, queryCancel := context.WithTimeout(context.Background(), 10*time.Second)
	queryConn, err := pgx.Connect(queryCtx, relayDSN)
	if err != nil {
		queryCancel()
		t.Fatalf("не удалось подключиться к PostgreSQL через тестовый прокси: %s", sanitized(err, relayDSN))
	}
	var databaseName string
	if err := queryConn.QueryRow(queryCtx, "SELECT current_database()").Scan(&databaseName); err != nil {
		queryCancel()
		_ = queryConn.Close(context.Background())
		t.Fatalf("SQL-запрос через тестовый прокси не выполнился: %s", sanitized(err, relayDSN))
	}
	_ = queryConn.Close(queryCtx)
	queryCancel()
	if databaseName != coreDatabase {
		t.Fatalf("SQL-запрос вернул базу %q, ожидалась %q", databaseName, coreDatabase)
	}

	// 3. PostgreSQL снова недоступен: активное соединение разрывается.
	relay.pause()
	body, elapsed = waitForHTTPStatus(t, client, readyURL, http.StatusServiceUnavailable)
	t.Logf("база снова недоступна: /readyz 503 через %s: %s", elapsed, body)
	record(body)
	assertReadyDocument(t, body, health.StatusDegraded, map[string]string{
		"database": health.CheckFailed,
		"storage":  health.CheckNotIntegrated,
	})

	body = record(getWithStatus(t, client, statusURL, http.StatusServiceUnavailable))
	assertStatusDocument(t, body, health.StatusDegraded, map[string]string{
		"database": health.CheckFailed,
		"storage":  health.CheckNotIntegrated,
	})

	if body = record(getWithStatus(t, client, healthURL, http.StatusOK)); !isAlive(t, body) {
		t.Fatalf("/healthz при повторно недоступной базе вернул %s", body)
	}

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

func assertReadyDocument(t *testing.T, body []byte, status string, want map[string]string) {
	t.Helper()
	document := decodeReady(t, body)
	if document.Status != status {
		t.Fatalf("/readyz вернул статус %q, ожидался %q: %s", document.Status, status, body)
	}
	assertChecks(t, document.Checks, want)
}

func assertStatusDocument(t *testing.T, body []byte, status string, want map[string]string) {
	t.Helper()
	document := decodeStatus(t, body)
	if document.Service != "core-api" {
		t.Fatalf("/v1/status вернул сервис %q, ожидался core-api", document.Service)
	}
	if document.Status != status {
		t.Fatalf("/v1/status вернул статус %q, ожидался %q: %s", document.Status, status, body)
	}
	assertChecks(t, document.Checks, want)
}

func assertChecks(t *testing.T, checks []checkState, want map[string]string) {
	t.Helper()
	if len(checks) != len(want) {
		t.Fatalf("получено %d проверок, ожидалось %d: %+v", len(checks), len(want), checks)
	}
	states := make(map[string]string, len(checks))
	for _, check := range checks {
		states[check.Name] = check.State
	}
	for name, state := range want {
		if got := states[name]; got != state {
			t.Fatalf("проверка %s в состоянии %q, ожидалось %q: %+v", name, got, state, checks)
		}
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
