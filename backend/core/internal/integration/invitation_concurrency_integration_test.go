//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/andr-235/familyspace/core/internal/session"
)

// invitationCall выполняет запрос без testing.T: вызовы запускаются в
// горутинах, где t.Fatalf запрещён.
func invitationCall(client *http.Client, method, url string, body []byte, csrfHeader, csrfBody string) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	if csrfHeader != "" {
		request.Header.Set(session.CSRFHeader, csrfHeader)
	}
	// Production-Host из allowlist: запрос к httptest-серверу на другом порту
	// иначе получил бы скрытый 404.
	request.Host = setupTestHost
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, err
	}
	return response.StatusCode, raw, nil
}

type invitationResult struct {
	status int
	body   []byte
	err    error
}

// newOwnerSessionClient создаёт независимую сессию владельца и возвращает
// клиент с CSRF сессии. Пароль владельца известен тесту.
func (e *setupEnvironment) newOwnerSessionClient(t *testing.T) (*http.Client, string) {
	t.Helper()
	client := e.newClient(t)
	_, csrfToken := e.loginOK(t, client)
	return client, csrfToken
}

func TestInvitationConcurrentCreateKeepsSingleActive(t *testing.T) {
	env := newSetupEnvironment(t)
	env.setUpOwner(t)

	clients := make([]*http.Client, 2)
	csrfTokens := make([]string, 2)
	for index := range clients {
		clients[index], csrfTokens[index] = env.newOwnerSessionClient(t)
	}

	start := make(chan struct{})
	results := make([]invitationResult, len(clients))
	var wait sync.WaitGroup
	for index := range clients {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			status, body, err := invitationCall(clients[index], http.MethodPost,
				env.server.URL+"/v1/invitations", []byte("{}"), csrfTokens[index], "")
			results[index] = invitationResult{status: status, body: body, err: err}
		}()
	}
	close(start)
	wait.Wait()

	tokens := make([]string, 0, len(results))
	for index, result := range results {
		if result.err != nil {
			t.Fatalf("конкурентный выпуск %d не выполнен: %v", index, result.err)
		}
		if result.status != http.StatusCreated {
			t.Fatalf("конкурентный выпуск %d вернул %d: %s", index, result.status, result.body)
		}
		var body map[string]any
		if err := json.Unmarshal(result.body, &body); err != nil {
			t.Fatalf("ответ выпуска %d не JSON: %v", index, err)
		}
		token, _ := body["token"].(string)
		if token == "" {
			t.Fatalf("ответ выпуска %d не содержит токен", index)
		}
		tokens = append(tokens, token)
	}

	// Блокировка пространства сериализует выпуски: каждый следующий отзывает
	// предыдущее приглашение, поэтому действующим остаётся ровно одно.
	if active := env.invitationCount(t, "active"); active != 1 {
		t.Fatalf("после конкурентного выпуска активных приглашений %d, ожидалось 1", active)
	}
	if revoked := env.invitationCount(t, "revoked"); revoked != 1 {
		t.Fatalf("отозванных приглашений %d, ожидалось 1", revoked)
	}
	activeStates := 0
	for _, token := range tokens {
		if env.invitationByToken(t, token).State == "active" {
			activeStates++
		}
	}
	if activeStates != 1 {
		t.Fatalf("действительных токенов из ответов %d, ожидался 1", activeStates)
	}
}

func TestInvitationConcurrentActivationSucceedsOnce(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	const workers = 2
	clients := make([]*http.Client, workers)
	preAuth := make([]string, workers)
	bodies := make([][]byte, workers)
	for index := 0; index < workers; index++ {
		clients[index] = env.newClient(t)
		preAuth[index] = env.fetchAuthCSRF(t, clients[index])
		raw, err := json.Marshal(map[string]string{
			"csrf_token":   preAuth[index],
			"token":        token,
			"login":        participantLogin,
			"display_name": participantName,
			"password":     participantPassword,
		})
		if err != nil {
			t.Fatalf("тело активации не собрано: %v", err)
		}
		bodies[index] = raw
	}

	start := make(chan struct{})
	results := make([]invitationResult, workers)
	var wait sync.WaitGroup
	for index := 0; index < workers; index++ {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			status, body, err := invitationCall(clients[index], http.MethodPost,
				env.server.URL+"/v1/invitations/activate", bodies[index], "", "")
			results[index] = invitationResult{status: status, body: body, err: err}
		}()
	}
	close(start)
	wait.Wait()

	statuses := make([]int, 0, workers)
	for index, result := range results {
		if result.err != nil {
			t.Fatalf("конкурентная активация %d не выполнена: %v", index, result.err)
		}
		statuses = append(statuses, result.status)
	}
	sort.Ints(statuses)
	want := []int{http.StatusCreated, http.StatusConflict}
	if len(statuses) != len(want) || statuses[0] != want[0] || statuses[1] != want[1] {
		t.Fatalf("коды конкурентной активации = %v, ожидались %v", statuses, want)
	}
	for index, result := range results {
		if result.status != http.StatusConflict {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(result.body, &body); err != nil {
			t.Fatalf("ответ отказа не JSON: %v", err)
		}
		if body["code"] != "invitation_invalid" {
			t.Fatalf("активация %d: код ошибки %v", index, body["code"])
		}
	}

	if accounts := env.count(t, "accounts"); accounts != 2 {
		t.Fatalf("после конкурентной активации аккаунтов %d, ожидалось 2", accounts)
	}
	if memberships := env.count(t, "memberships"); memberships != 2 {
		t.Fatalf("членств %d, ожидалось 2", memberships)
	}
	row := env.invitationByToken(t, token)
	if row.State != "used" || row.UsedAt == nil {
		t.Fatalf("приглашение: state=%q used_at=%v", row.State, row.UsedAt)
	}
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func TestInvitationSecretsStayOutOfLogsErrorsAndOtherTables(t *testing.T) {
	env := newSetupEnvironment(t)
	ownerCSRF := env.setUpOwner(t)
	token, _, _ := env.createInvitation(t, ownerCSRF)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)

	// Отказ проверки ввода: тело ответа не повторяет токен и пароль.
	invalid, err := json.Marshal(map[string]string{
		"csrf_token":   csrfToken,
		"token":        token,
		"login":        participantLogin,
		"display_name": participantName,
		"password":     "short",
	})
	if err != nil {
		t.Fatalf("тело не собрано: %v", err)
	}
	response := env.postAs(t, client, "/v1/invitations/activate", string(invalid), "")
	if response.Status != http.StatusBadRequest {
		t.Fatalf("неверный пароль: код %d, ожидался 400", response.Status)
	}
	assertNoSensitiveValues(t, "ответ с ошибкой ввода", response.string(t), token)

	// Отказ домена: неизвестный токен. Ошибка не содержит идентификаторов.
	unknown, err := json.Marshal(map[string]string{
		"csrf_token":   csrfToken,
		"token":        unknownToken(t),
		"login":        participantLogin,
		"display_name": participantName,
		"password":     participantPassword,
	})
	if err != nil {
		t.Fatalf("тело не собрано: %v", err)
	}
	response = env.postAs(t, client, "/v1/invitations/activate", string(unknown), "")
	if response.Status != http.StatusConflict {
		t.Fatalf("неизвестный токен: код %d, ожидался 409", response.Status)
	}
	assertNoSensitiveValues(t, "ответ с доменной ошибкой", response.string(t), token, participantPassword)
	if uuidPattern.Match(response.Body) {
		t.Fatalf("ответ об ошибке содержит внутренний идентификатор: %s", response.string(t))
	}

	// Успешная активация: ответ содержит токен сессии и CSRF, но не токен
	// приглашения и не пароль.
	activation, err := json.Marshal(map[string]string{
		"csrf_token":   csrfToken,
		"token":        token,
		"login":        participantLogin,
		"display_name": participantName,
		"password":     participantPassword,
	})
	if err != nil {
		t.Fatalf("тело не собрано: %v", err)
	}
	response = env.postAs(t, client, "/v1/invitations/activate", string(activation), "")
	if response.Status != http.StatusCreated {
		t.Fatalf("активация вернула %d: %s", response.Status, response.string(t))
	}
	assertNoSensitiveValues(t, "ответ активации", response.string(t), token, participantPassword)

	logs := env.logs.String()
	if !strings.Contains(logs, "/v1/invitations") {
		t.Fatal("журнал не содержит запросов приглашений: проверка утечки неинформативна")
	}
	assertNoSensitiveValues(t, "журнал приглашений", logs, token, participantPassword)

	// Сырой токен не сохраняется ни в одной таблице: проверяются строка
	// приглашения, аудит и сессии в сериализованном виде.
	for _, table := range []string{"invitations", "audit_events", "sessions"} {
		var leaked int
		query := "SELECT count(*) FROM " + table + " t WHERE strpos(row_to_json(t)::text, $1) > 0"
		if err := env.schema.conn.QueryRow(testContext(t), query, token).Scan(&leaked); err != nil {
			t.Fatalf("не удалось проверить утечку токена в %s: %v", table, err)
		}
		if leaked != 0 {
			t.Fatalf("сырой токен приглашения найден в таблице %s", table)
		}
	}
}
