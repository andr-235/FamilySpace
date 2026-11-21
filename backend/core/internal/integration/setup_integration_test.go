//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/setup"
)

// TestSetupCreatesOwnerInOneTransaction проверяет полный набор инвариантов
// задачи 2.2 на реальной PostgreSQL.
func TestSetupCreatesOwnerInOneTransaction(t *testing.T) {
	env := newSetupEnvironment(t)

	status := env.get(t, "/v1/setup/status")
	if status.Status != http.StatusOK {
		t.Fatalf("GET /v1/setup/status до настройки вернул %d: %s", status.Status, status.string(t))
	}
	if got := status.json(t)["status"]; got != "setup_required" {
		t.Fatalf("status = %v, ожидался setup_required", got)
	}

	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", response.Status, response.string(t))
	}
	// Ответ персональный, но не содержит пароля и хеша.
	body := response.string(t)
	assertNoSensitiveValues(t, "ответ настройки", body, setupTestPassword, "$argon2id$")
	if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}

	// Сессия владельца выдаётся, но её значение не попадает в тело ответа.
	sessionToken := sessionCookie(t, response)
	if bodyContains(response, sessionToken) {
		t.Fatal("тело ответа содержит токен сессии")
	}

	passwords, accounts, memberships, sessions := env.counts(t)
	if accounts != 1 || memberships != 1 || sessions != 1 {
		t.Fatalf("создано accounts=%d memberships=%d sessions=%d, ожидалось 1/1/1",
			accounts, memberships, sessions)
	}

	owner := env.readOwner(t)
	if passwords != 1 || owner.SpaceState != "active" {
		t.Fatalf("spaces=%d state=%q, ожидалось 1 active", passwords, owner.SpaceState)
	}
	if owner.OwnerMembership == "" || owner.OwnerMembership != owner.MembershipID {
		t.Fatal("указатель владельца не ссылается на созданное членство")
	}
	if owner.SpaceID != owner.MembershipSpace {
		t.Fatal("членство владельца принадлежит другому пространству")
	}
	if owner.Slot != 1 || owner.MembershipState != "active" {
		t.Fatalf("членство владельца: slot=%d state=%q, ожидалось 1 active", owner.Slot, owner.MembershipState)
	}
	if owner.MembershipsCount != 1 {
		t.Fatalf("активных членств %d, ожидалось 1", owner.MembershipsCount)
	}
	if owner.AccountLogin != setupTestLogin || owner.AccountName != setupTestName || owner.AccountState != "active" {
		t.Fatalf("аккаунт владельца: login=%q name=%q state=%q",
			owner.AccountLogin, owner.AccountName, owner.AccountState)
	}
	if owner.AuthorAlias != "Участник 1" {
		t.Fatalf("author_alias = %q, ожидался «Участник 1»", owner.AuthorAlias)
	}
	for _, personal := range []string{setupTestLogin, setupTestName} {
		if strings.Contains(owner.AuthorAlias, personal) {
			t.Fatalf("author_alias раскрывает личные данные %q", personal)
		}
	}

	// Пароль хранится только в виде Argon2id-хеша.
	if !strings.HasPrefix(string(owner.PasswordHash), "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("password_hash не содержит параметров ADR 0008: %q", string(owner.PasswordHash))
	}
	if string(owner.PasswordHash) == setupTestPassword {
		t.Fatal("password_hash содержит открытый пароль")
	}
	ok, err := password.Verify(setupTestPassword, owner.PasswordHash)
	if err != nil {
		t.Fatalf("проверка сохранённого хеша вернула ошибку: %v", err)
	}
	if !ok {
		t.Fatal("сохранённый хеш не подтверждает исходный пароль")
	}

	var plaintextRows int
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT count(*) FROM accounts WHERE password_hash = convert_to($1, 'UTF8')`,
		setupTestPassword).Scan(&plaintextRows); err != nil {
		t.Fatalf("не удалось проверить отсутствие открытого пароля: %v", err)
	}
	if plaintextRows != 0 {
		t.Fatal("в accounts найден открытый пароль")
	}

	// FK владельца: указатель не может ссылаться на членство чужого пространства.
	ctx := testContext(t)
	var foreignSpaceID, foreignAccountID string
	if err := env.schema.conn.QueryRow(ctx,
		`INSERT INTO spaces (state, purge_started_at, purged_at) VALUES ('purged', now(), now()) RETURNING id`,
	).Scan(&foreignSpaceID); err != nil {
		t.Fatalf("не удалось создать очищенное пространство для проверки FK: %v", err)
	}
	foreignAccountID = insertAccount(t, ctx, env.schema.conn, "foreign-owner")
	var foreignMembershipID string
	if err := env.schema.conn.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		VALUES ($1, $2, 1, 'active', 'Участник 1') RETURNING id`,
		foreignSpaceID, foreignAccountID,
	).Scan(&foreignMembershipID); err != nil {
		t.Fatalf("не удалось создать чужое членство: %v", err)
	}
	_, err = env.schema.conn.Exec(ctx,
		`UPDATE spaces SET owner_membership_id = $2 WHERE id = $1`,
		owner.SpaceID, foreignMembershipID)
	expectViolation(t, err, "23503", "spaces_owner_membership_fk",
		"указатель владельца на членство чужого пространства")

	// После настройки мастер закрыт, а прямой вызов сервиса отказывает.
	if _, err := env.service.CreateOwner(ctx, setup.Owner{
		Login: "second-owner", DisplayName: "Второй", PasswordHash: owner.PasswordHash,
	}); !errors.Is(err, setup.ErrConfigured) {
		t.Fatalf("CreateOwner после настройки вернул %v, ожидался ErrConfigured", err)
	}
	accountsAfter, _, _, _ := env.counts(t)
	if accountsAfter != 2 {
		// Второй аккаунт появился только из проверки FK, не из настройки.
		t.Fatalf("аккаунтов %d, ожидалось 2 (владелец и служебный для FK)", accountsAfter)
	}
}

// TestSetupConcurrentCreatesSingleSpace проверяет, что конкурентные запросы
// создают ровно одно пространство и не оставляют аккаунтов проигравших.
func TestSetupConcurrentCreatesSingleSpace(t *testing.T) {
	env := newSetupEnvironment(t)
	csrfToken := env.fetchCSRF(t)

	const attempts = 4
	var (
		waitGroup sync.WaitGroup
		mutex     sync.Mutex
		statuses  = make(map[int]int, attempts)
		logins    = make(map[string]struct{}, attempts)
	)

	for index := 0; index < attempts; index++ {
		login := fmt.Sprintf("owner-%d", index)
		waitGroup.Add(1)
		go func(login string) {
			defer waitGroup.Done()

			request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/setup",
				strings.NewReader(setupPayload(login, setupTestName, setupTestPassword, csrfToken)))
			if err != nil {
				t.Errorf("запрос не создан: %v", err)
				return
			}
			request.Host = setupTestHost
			request.Header.Set("Origin", setupTestOrigin)
			request.Header.Set("Content-Type", "application/json")

			response, err := env.client.Do(request)
			if err != nil {
				t.Errorf("конкурентный запрос не выполнен: %v", err)
				return
			}
			defer func() { _ = response.Body.Close() }()

			var body map[string]string
			_ = json.NewDecoder(response.Body).Decode(&body)

			mutex.Lock()
			defer mutex.Unlock()
			statuses[response.StatusCode]++
			if response.StatusCode == http.StatusCreated {
				logins[body["login"]] = struct{}{}
			}
		}(login)
	}
	waitGroup.Wait()

	if statuses[http.StatusCreated] != 1 {
		t.Fatalf("успешных настройек %d, ожидалась 1 (все ответы: %v)",
			statuses[http.StatusCreated], statuses)
	}
	if statuses[http.StatusNotFound] != attempts-1 {
		t.Fatalf("безопасных отказов 404 %d, ожидалось %d (все ответы: %v)",
			statuses[http.StatusNotFound], attempts-1, statuses)
	}
	if len(logins) != 1 {
		t.Fatalf("успешных логинов %d, ожидался 1", len(logins))
	}

	spaces, accounts, memberships, sessions := env.counts(t)
	if spaces != 1 || accounts != 1 || memberships != 1 || sessions != 1 {
		t.Fatalf("после конкурентной настройки spaces=%d accounts=%d memberships=%d sessions=%d, ожидалось 1/1/1/1",
			spaces, accounts, memberships, sessions)
	}

	owner := env.readOwner(t)
	if _, ok := logins[owner.AccountLogin]; !ok {
		t.Fatalf("победивший логин %q не совпадает с ответом 201", owner.AccountLogin)
	}
	if countRows(t, testContext(t), env.schema.conn,
		`SELECT count(*) FROM accounts WHERE login <> $1`, owner.AccountLogin) != 0 {
		t.Fatal("проигравшие запросы оставили аккаунты")
	}
}

// TestSetupConcurrentSameLoginClosesWizard проверяет гонку запросов с
// одинаковыми данными: проигравшие видят закрытый мастер, а не конфликт логина.
func TestSetupConcurrentSameLoginClosesWizard(t *testing.T) {
	env := newSetupEnvironment(t)
	csrfToken := env.fetchCSRF(t)
	body := setupPayload(setupTestLogin, setupTestName, setupTestPassword, csrfToken)

	const attempts = 4
	var (
		waitGroup sync.WaitGroup
		mutex     sync.Mutex
		statuses  = make(map[int]int, attempts)
	)

	for index := 0; index < attempts; index++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()

			request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/setup",
				strings.NewReader(body))
			if err != nil {
				t.Errorf("запрос не создан: %v", err)
				return
			}
			request.Host = setupTestHost
			request.Header.Set("Origin", setupTestOrigin)
			request.Header.Set("Content-Type", "application/json")

			response, err := env.client.Do(request)
			if err != nil {
				t.Errorf("конкурентный запрос не выполнен: %v", err)
				return
			}
			defer func() { _ = response.Body.Close() }()
			_, _ = io.Copy(io.Discard, response.Body)

			mutex.Lock()
			defer mutex.Unlock()
			statuses[response.StatusCode]++
		}()
	}
	waitGroup.Wait()

	if statuses[http.StatusCreated] != 1 {
		t.Fatalf("успешных настройек %d, ожидалась 1 (все ответы: %v)",
			statuses[http.StatusCreated], statuses)
	}
	if statuses[http.StatusNotFound] != attempts-1 {
		t.Fatalf("закрытий мастера %d, ожидалось %d (все ответы: %v)",
			statuses[http.StatusNotFound], attempts-1, statuses)
	}
	if statuses[http.StatusConflict] != 0 {
		t.Fatalf("конфликтов логина %d, ожидалось 0 (все ответы: %v)",
			statuses[http.StatusConflict], statuses)
	}

	spaces, accounts, memberships, sessions := env.counts(t)
	if spaces != 1 || accounts != 1 || memberships != 1 || sessions != 1 {
		t.Fatalf("после конкурентной настройки spaces=%d accounts=%d memberships=%d sessions=%d, ожидалось 1/1/1/1",
			spaces, accounts, memberships, sessions)
	}
}

// TestSetupRollsBackOnFailure проверяет, что отказ на последнем шаге
// транзакции не оставляет ни аккаунта, ни пространства, ни членства.
func TestSetupRollsBackOnFailure(t *testing.T) {
	env := newSetupEnvironment(t)

	ctx := testContext(t)
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE FUNCTION fs_test_fail_owner() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'fs_test_failure';
		END $$`); err != nil {
		t.Fatalf("не удалось создать тестовую функцию: %v", err)
	}
	if _, err := env.schema.conn.Exec(ctx, `
		CREATE TRIGGER fs_test_fail_owner
		BEFORE UPDATE OF owner_membership_id ON spaces
		FOR EACH ROW EXECUTE FUNCTION fs_test_fail_owner()`); err != nil {
		t.Fatalf("не удалось создать тестовый триггер: %v", err)
	}

	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusServiceUnavailable {
		t.Fatalf("POST /v1/setup при отказе транзакции вернул %d: %s",
			response.Status, response.string(t))
	}

	spaces, accounts, memberships, sessions := env.counts(t)
	if spaces != 0 || accounts != 0 || memberships != 0 || sessions != 0 {
		t.Fatalf("откат оставил spaces=%d accounts=%d memberships=%d sessions=%d",
			spaces, accounts, memberships, sessions)
	}
	assertNoSensitiveValues(t, "журнал отката", env.logs.String(), setupTestPassword)
}

// TestSetupClosedAfterConfigured проверяет 404 на всех setup-маршрутах, включая
// новый процесс без состояния в памяти.
func TestSetupClosedAfterConfigured(t *testing.T) {
	env := newSetupEnvironment(t)

	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", response.Status, response.string(t))
	}

	csrfToken := env.fetchCSRFBeforeSetup(t)

	assertSetupHidden(t, env, csrfToken)

	// Повторная настройка не создаёт второго пространства и аккаунта.
	spaces, accounts, memberships, _ := env.counts(t)
	if spaces != 1 || accounts != 1 || memberships != 1 {
		t.Fatalf("после повторного запроса spaces=%d accounts=%d memberships=%d",
			spaces, accounts, memberships)
	}

	// «Перезапуск»: новый пул, издатель CSRF, ограничитель и обработчик на той
	// же схеме. Источник истины — PostgreSQL, а не память процесса.
	restarted := newSetupEnvironmentOn(t, env.schema)
	assertSetupHidden(t, restarted, restarted.fetchCSRFBeforeSetup(t))

	spaces, accounts, _, _ = env.counts(t)
	if spaces != 1 || accounts != 1 {
		t.Fatalf("после перезапуска spaces=%d accounts=%d, ожидалось 1/1", spaces, accounts)
	}
}

// fetchCSRFBeforeSetup получает пару, даже если мастер уже закрыт. Так
// проверяется, что скрытие маршрута не зависит от наличия пары.
func (e *setupEnvironment) fetchCSRFBeforeSetup(t *testing.T) string {
	t.Helper()
	response := e.get(t, "/v1/setup/csrf")
	token, _ := response.json(t)["csrf_token"].(string)
	return token
}

func assertSetupHidden(t *testing.T, env *setupEnvironment, csrfToken string) {
	t.Helper()

	for _, path := range []string{"/v1/setup/status", "/v1/setup/csrf"} {
		response := env.get(t, path)
		if response.Status != http.StatusNotFound {
			t.Fatalf("GET %s после настройки вернул %d: %s", path, response.Status, response.string(t))
		}
		if got := response.json(t)["code"]; got != "not_found" {
			t.Fatalf("GET %s: code = %v, ожидался not_found", path, got)
		}
	}

	body := setupPayload("another-owner", "Другой", setupTestPassword, csrfToken)
	response := env.post(t, "/v1/setup", body)
	if response.Status != http.StatusNotFound {
		t.Fatalf("POST /v1/setup после настройки вернул %d: %s", response.Status, response.string(t))
	}
	if got := response.json(t)["code"]; got != "not_found" {
		t.Fatalf("POST /v1/setup: code = %v, ожидался not_found", got)
	}
}

// TestSetupPendingDeletionKeepsWizardClosed проверяет, что pending_deletion и
// purging не открывают мастер: источник истины — состояние spaces.
func TestSetupPendingDeletionKeepsWizardClosed(t *testing.T) {
	env := newSetupEnvironment(t)
	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", response.Status, response.string(t))
	}

	ctx := testContext(t)
	// pending_deletion не открывает мастер, хотя персональные данные ещё есть.
	if _, err := env.schema.conn.Exec(ctx, `
		UPDATE spaces SET state = 'pending_deletion', deletion_started_at = now(),
		       purge_not_before = now(), purge_effective_at = now()`); err != nil {
		t.Fatalf("не удалось перевести пространство в pending_deletion: %v", err)
	}
	if status := env.get(t, "/v1/setup/status"); status.Status != http.StatusNotFound {
		t.Fatalf("pending_deletion: GET /v1/setup/status вернул %d, ожидался 404", status.Status)
	}

	// purging тоже не открывает мастер.
	if _, err := env.schema.conn.Exec(ctx, `
		UPDATE spaces SET state = 'purging', purge_started_at = now()`); err != nil {
		t.Fatalf("не удалось перевести пространство в purging: %v", err)
	}
	if status := env.get(t, "/v1/setup/status"); status.Status != http.StatusNotFound {
		t.Fatalf("purging: GET /v1/setup/status вернул %d, ожидался 404", status.Status)
	}

	// После purged мастер снова доступен: очистка удалила персональные данные.
	if _, err := env.schema.conn.Exec(ctx,
		`UPDATE spaces SET state = 'purged', purged_at = now()`); err != nil {
		t.Fatalf("не удалось перевести пространство в purged: %v", err)
	}
	status := env.get(t, "/v1/setup/status")
	if status.Status != http.StatusOK {
		t.Fatalf("purged: GET /v1/setup/status вернул %d, ожидался 200: %s",
			status.Status, status.string(t))
	}
}

// TestSetupRateLimitAndRecovery проверяет лимит 5 попыток за 15 минут и
// восстановление после окна без постоянной блокировки.
func TestSetupRateLimitAndRecovery(t *testing.T) {
	env := newSetupEnvironment(t)

	for attempt := 1; attempt <= 5; attempt++ {
		response := env.post(t, "/v1/setup",
			setupPayload(setupTestLogin, setupTestName, setupTestPassword, "wrong-token"))
		if response.Status != http.StatusForbidden {
			t.Fatalf("попытка %d: код %d, ожидался 403", attempt, response.Status)
		}
	}

	blocked := env.post(t, "/v1/setup",
		setupPayload(setupTestLogin, setupTestName, setupTestPassword, "wrong-token"))
	if blocked.Status != http.StatusTooManyRequests {
		t.Fatalf("шестая попытка: код %d, ожидался 429: %s", blocked.Status, blocked.string(t))
	}
	if blocked.Header.Get("Retry-After") == "" {
		t.Fatal("ответ 429 не содержит Retry-After")
	}
	if blocked.json(t)["code"] != "rate_limited" {
		t.Fatalf("code = %v, ожидался rate_limited", blocked.json(t)["code"])
	}

	if spaces, accounts, _, _ := env.counts(t); spaces != 0 || accounts != 0 {
		t.Fatalf("лимит попыток создал данные: spaces=%d accounts=%d", spaces, accounts)
	}

	env.clock.Advance(15*time.Minute + time.Second)

	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("после окна настройка вернула %d: %s", response.Status, response.string(t))
	}
	if spaces, _, _, _ := env.counts(t); spaces != 1 {
		t.Fatalf("spaces=%d после восстановления, ожидалось 1", spaces)
	}
}

func httpapiWindowPlusSecond() time.Duration {
	return 15*time.Minute + time.Second
}

// TestSetupRejectsInvalidRequests проверяет JSON, content type и валидацию
// данных без создания строк.
func TestSetupRejectsInvalidRequests(t *testing.T) {
	env := newSetupEnvironmentLimited(t, newMigratedSchema(t), 100)
	csrfToken := env.fetchCSRF(t)

	tests := []struct {
		name        string
		body        string
		contentType string
		wantStatus  int
		wantCode    string
	}{
		{name: "битый JSON", body: `{"login":`, contentType: "application/json",
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "неизвестное поле", body: strings.TrimSuffix(
			setupPayload(setupTestLogin, setupTestName, setupTestPassword, csrfToken), "}") + `,"admin":true}`,
			contentType: "application/json", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "короткий логин", body: setupPayload("ab", setupTestName, setupTestPassword, csrfToken),
			contentType: "application/json", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "короткий пароль", body: setupPayload(setupTestLogin, setupTestName, "short", csrfToken),
			contentType: "application/json", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "пустое имя", body: setupPayload(setupTestLogin, "   ", setupTestPassword, csrfToken),
			contentType: "application/json", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "без content type", body: setupPayload(setupTestLogin, setupTestName, setupTestPassword, csrfToken),
			contentType: "", wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "чужой content type", body: setupPayload(setupTestLogin, setupTestName, setupTestPassword, csrfToken),
			contentType: "text/plain", wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "слишком большое тело", body: `{"login":"` + strings.Repeat("a", 9000) + `"}`,
			contentType: "application/json", wantStatus: http.StatusRequestEntityTooLarge, wantCode: "request_too_large"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/setup",
				strings.NewReader(test.body))
			if err != nil {
				t.Fatalf("запрос не создан: %v", err)
			}
			request.Host = setupTestHost
			request.Header.Set("Origin", setupTestOrigin)
			if test.contentType != "" {
				request.Header.Set("Content-Type", test.contentType)
			}

			response := env.request(t, request)
			if response.Status != test.wantStatus {
				t.Fatalf("код = %d, ожидался %d: %s", response.Status, test.wantStatus, response.string(t))
			}
			if got := response.json(t)["code"]; got != test.wantCode {
				t.Fatalf("code = %v, ожидался %q", got, test.wantCode)
			}
		})
	}

	spaces, accounts, memberships, sessions := env.counts(t)
	if spaces != 0 || accounts != 0 || memberships != 0 || sessions != 0 {
		t.Fatalf("некорректные запросы создали spaces=%d accounts=%d memberships=%d sessions=%d",
			spaces, accounts, memberships, sessions)
	}
}

// TestSetupDoesNotLeakSecrets проверяет журнал, ответы и базу.
func TestSetupDoesNotLeakSecrets(t *testing.T) {
	env := newSetupEnvironment(t)
	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", response.Status, response.string(t))
	}

	owner := env.readOwner(t)
	sessionToken := sessionCookie(t, response)
	hash := string(owner.PasswordHash)

	logs := env.logs.String()
	for label, text := range map[string]string{
		"журнал":     logs,
		"ответ 201":  response.string(t),
		"GET status": env.get(t, "/v1/setup/status").string(t),
	} {
		assertNoSensitiveValues(t, label, text, setupTestPassword, hash, sessionToken)
	}

	if strings.Contains(logs, "password") || strings.Contains(logs, hash[:16]) {
		t.Fatal("журнал содержит поле или фрагмент хеша пароля")
	}
}

// TestSetupLogsDoNotContainPasswordOnRejectedRequest проверяет отказ по
// CSRF/Origin: сообщения и журнал не содержат пароля из тела.
func TestSetupLogsDoNotContainPasswordOnRejectedRequest(t *testing.T) {
	env := newSetupEnvironment(t)
	token := env.fetchCSRF(t)
	body := setupPayload(setupTestLogin, setupTestName, setupTestPassword, token)

	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/setup", strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	request.Header.Set("Origin", "http://evil.example")
	request.Header.Set("Content-Type", "application/json")

	response := env.request(t, request)
	if response.Status != http.StatusForbidden {
		t.Fatalf("код = %d, ожидался 403", response.Status)
	}
	assertNoSensitiveValues(t, "журнал отказанного запроса", env.logs.String(), setupTestPassword)
	assertNoSensitiveValues(t, "ответ отказанного запроса", response.string(t), setupTestPassword)

	if spaces, accounts, _, _ := env.counts(t); spaces != 0 || accounts != 0 {
		t.Fatal("отказанный запрос создал данные")
	}
}

// TestSetupRejectsDuplicateLoginFromLeftoverAccount проверяет отказ 409 при
// занятом логине без оставшейся строки пространства.
func TestSetupRejectsDuplicateLoginFromLeftoverAccount(t *testing.T) {
	env := newSetupEnvironment(t)
	ctx := testContext(t)
	// Аккаунт без пространства возможен только как остаток прошлых операций;
	// схема это допускает.
	insertAccount(t, ctx, env.schema.conn, setupTestLogin)

	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusConflict {
		t.Fatalf("код = %d, ожидался 409: %s", response.Status, response.string(t))
	}
	if spaces, _, _, _ := env.counts(t); spaces != 0 {
		t.Fatal("конфликт логина создал пространство")
	}
	// Транзакция не создала членство и не изменила существующий аккаунт.
	if memberships := env.count(t, "memberships"); memberships != 0 {
		t.Fatalf("создано членств %d, ожидалось 0", memberships)
	}
}

// TestSetupServiceUnavailable проверяет 503 при недоступной базе без раскрытия
// деталей подключения.
func TestSetupServiceUnavailable(t *testing.T) {
	env := newSetupEnvironment(t)
	env.pool.Close()

	response := env.get(t, "/v1/setup/status")
	if response.Status != http.StatusServiceUnavailable {
		t.Fatalf("код = %d, ожидался 503: %s", response.Status, response.string(t))
	}
	if got := response.json(t)["code"]; got != "unavailable" {
		t.Fatalf("code = %v, ожидался unavailable", got)
	}
	assertNoSecrets(t, "ответ 503", response.string(t), coreDSN(t))
	assertNoSecrets(t, "журнал 503", env.logs.String(), coreDSN(t))
}

// Дополнительная проверка: состояние настройки переживает отмену контекста
// запроса и не остаётся в памяти процесса.
func TestSetupUsesDatabaseState(t *testing.T) {
	env := newSetupEnvironment(t)
	if _, err := env.service.Configured(testContext(t)); err != nil {
		t.Fatalf("Configured() вернул ошибку: %v", err)
	}

	// Вставка пространства напрямую делает мастер недоступным без какого-либо
	// вызова настройки и без состояния в обработчике.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := env.schema.conn.Exec(ctx, `INSERT INTO spaces (state) VALUES ('active')`); err != nil {
		t.Fatalf("не удалось вставить пространство: %v", err)
	}
	if status := env.get(t, "/v1/setup/status"); status.Status != http.StatusNotFound {
		t.Fatalf("GET /v1/setup/status вернул %d, ожидался 404", status.Status)
	}
}
