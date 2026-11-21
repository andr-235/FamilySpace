//go:build integration

package integration

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/session"
)

// TestChangePasswordRevokesAllSessions проверяет смену пароля: новую соль и
// хеш, password_changed_at, отзыв всех сессий и запрет старого пароля.
func TestChangePasswordRevokesAllSessions(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupToken := sessionCookie(t, setupResponse)
	before := env.readOwner(t)

	firstClient := env.newClient(t)
	firstResponse, firstCSRF := env.loginOK(t, firstClient)
	firstToken := sessionCookie(t, firstResponse)

	secondClient := env.newClient(t)
	secondResponse, _ := env.loginOK(t, secondClient)
	secondToken := sessionCookie(t, secondResponse)

	const nextPassword = "новый пароль для семьи"
	changed := env.changePasswordAs(t, firstClient, firstCSRF, setupTestPassword, nextPassword)
	if changed.Status != http.StatusOK {
		t.Fatalf("POST /v1/auth/password вернул %d: %s", changed.Status, changed.string(t))
	}
	if body := changed.json(t); body["status"] != "password_changed" {
		t.Fatalf("status = %v", body["status"])
	}
	if cache := changed.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	if cookie := responseCookie(t, changed, session.CookieName); cookie != "" {
		t.Fatalf("смена пароля не очистила cookie сессии: %q", cookie)
	}
	assertNoSensitiveValues(t, "ответ смены пароля", changed.string(t),
		setupTestPassword, nextPassword, "$argon2id$", firstToken, firstCSRF)

	for label, value := range map[string]string{
		"первая сессия": firstToken,
		"вторая сессия": secondToken,
		"setup-сессия":  setupToken,
	} {
		reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", value, "", "")
		if reply.Status != http.StatusUnauthorized {
			t.Fatalf("%s после смены пароля вернула %d, ожидался 401: %s",
				label, reply.Status, reply.string(t))
		}
	}

	if active := env.activeSessionCount(t); active != 0 {
		t.Fatalf("после смены пароля осталось %d активных сессий", active)
	}
	var revokedWithReason int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM sessions
		WHERE revoked_reason = $1`, session.RevokedPasswordChange).Scan(&revokedWithReason); err != nil {
		t.Fatalf("не удалось проверить причину отзыва: %v", err)
	}
	if revokedWithReason < 3 {
		t.Fatalf("отозвано по причине password_change %d сессий, ожидалось не меньше 3", revokedWithReason)
	}

	after := env.readOwner(t)
	if string(after.PasswordHash) == string(before.PasswordHash) {
		t.Fatal("хеш пароля не изменился")
	}
	if !after.PasswordChanged.After(before.PasswordChanged) {
		t.Fatalf("password_changed_at не обновлён: %s -> %s", before.PasswordChanged, after.PasswordChanged)
	}

	old := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword)
	if old.Status != http.StatusUnauthorized {
		t.Fatalf("вход со старым паролем вернул %d, ожидался 401", old.Status)
	}

	fresh := env.newClient(t)
	if response := env.login(t, fresh, setupTestLogin, nextPassword); response.Status != http.StatusOK {
		t.Fatalf("вход с новым паролем вернул %d: %s", response.Status, response.string(t))
	}
	if me := env.meAs(t, fresh); me.Status != http.StatusOK {
		t.Fatalf("GET /v1/me после нового входа вернул %d: %s", me.Status, me.string(t))
	}
}

// TestChangePasswordRejectsWrongCurrent проверяет, что неверный текущий пароль
// не меняет пароль и не отзывает сессии.
func TestChangePasswordRejectsWrongCurrent(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	before := env.readOwner(t)

	client := env.newClient(t)
	_, csrfToken := env.loginOK(t, client)
	response := env.changePasswordAs(t, client, csrfToken, "wrong current password", "another password value")
	if response.Status != http.StatusUnauthorized {
		t.Fatalf("неверный текущий пароль вернул %d, ожидался 401: %s", response.Status, response.string(t))
	}
	if body := response.json(t); body["code"] != "invalid_credentials" {
		t.Fatalf("code = %v", body["code"])
	}
	assertNoSensitiveValues(t, "ответ смены пароля", response.string(t),
		setupTestPassword, "wrong current password", "$argon2id$")

	if me := env.meAs(t, client); me.Status != http.StatusOK {
		t.Fatalf("сессия отозвана после неверного текущего пароля: %d", me.Status)
	}
	after := env.readOwner(t)
	if string(after.PasswordHash) != string(before.PasswordHash) {
		t.Fatal("хеш пароля изменён при неверном текущем пароле")
	}
	if fresh := env.login(t, env.newClient(t), setupTestLogin, "another password value"); fresh.Status != http.StatusUnauthorized {
		t.Fatalf("новый пароль принят после неуспешной смены: %d", fresh.Status)
	}
}

// TestChangePasswordValidatesLength проверяет границы 12/1024 символа и отказ
// 11/1025 без изменения пароля.
func TestChangePasswordValidatesLength(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	_, csrfToken := env.loginOK(t, client)

	for _, test := range []struct {
		name     string
		value    string
		wantCode int
	}{
		{name: "11 символов", value: strings.Repeat("a", 11), wantCode: http.StatusBadRequest},
		{name: "1025 символов", value: strings.Repeat("a", 1025), wantCode: http.StatusBadRequest},
	} {
		response := env.changePasswordAs(t, client, csrfToken, setupTestPassword, test.value)
		if response.Status != test.wantCode {
			t.Fatalf("%s: код %d, ожидался %d: %s", test.name, response.Status, test.wantCode, response.string(t))
		}
		if body := response.json(t); body["code"] != "invalid_request" {
			t.Fatalf("%s: code = %v", test.name, body["code"])
		}
		assertNoSensitiveValues(t, test.name, response.string(t), test.value)
	}

	if me := env.meAs(t, client); me.Status != http.StatusOK {
		t.Fatalf("сессия отозвана при неверной длине нового пароля: %d", me.Status)
	}

	boundary := strings.Repeat("я", 12)
	response := env.changePasswordAs(t, client, csrfToken, setupTestPassword, boundary)
	if response.Status != http.StatusOK {
		t.Fatalf("пароль из 12 символов отклонён: %d %s", response.Status, response.string(t))
	}
	if fresh := env.login(t, env.newClient(t), setupTestLogin, boundary); fresh.Status != http.StatusOK {
		t.Fatalf("вход с паролем из 12 символов вернул %d: %s", fresh.Status, fresh.string(t))
	}

	longClient := env.newClient(t)
	longLogin := env.login(t, longClient, setupTestLogin, boundary)
	if longLogin.Status != http.StatusOK {
		t.Fatalf("вход с паролем из 12 символов вернул %d: %s", longLogin.Status, longLogin.string(t))
	}
	longCSRF, _ := longLogin.json(t)["csrf_token"].(string)
	if longCSRF == "" {
		t.Fatalf("вход не выдал CSRF сессии")
	}
	longest := strings.Repeat("б", password.MaxLength)
	response = env.changePasswordAs(t, longClient, longCSRF, boundary, longest)
	if response.Status != http.StatusOK {
		t.Fatalf("пароль из %d символов отклонён: %d %s",
			password.MaxLength, response.Status, response.string(t))
	}
	if fresh := env.login(t, env.newClient(t), setupTestLogin, longest); fresh.Status != http.StatusOK {
		t.Fatalf("вход с паролем из %d символов вернул %d: %s",
			password.MaxLength, fresh.Status, fresh.string(t))
	}
}

// TestConcurrentPasswordChangeAllowsSingleWinner проверяет блокировку аккаунта:
// два конкурентных запроса с одним текущим паролем не могут оба сменить пароль.
func TestConcurrentPasswordChangeAllowsSingleWinner(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	first := env.newClient(t)
	_, firstCSRF := env.loginOK(t, first)
	second := env.newClient(t)
	_, secondCSRF := env.loginOK(t, second)

	const (
		firstPassword  = "первый новый пароль"
		secondPassword = "второй новый пароль"
	)

	type result struct {
		status int
		body   string
	}
	results := make(chan result, 2)
	var wait sync.WaitGroup

	send := func(client *http.Client, csrfToken, next string) {
		defer wait.Done()
		response := env.changePasswordAs(t, client, csrfToken, setupTestPassword, next)
		results <- result{status: response.Status, body: response.string(t)}
	}

	wait.Add(2)
	go send(first, firstCSRF, firstPassword)
	go send(second, secondCSRF, secondPassword)
	wait.Wait()
	close(results)

	winners := 0
	for outcome := range results {
		switch outcome.status {
		case http.StatusOK:
			winners++
		case http.StatusUnauthorized, http.StatusConflict:
		default:
			t.Fatalf("неожиданный код конкурентной смены: %d %s", outcome.status, outcome.body)
		}
	}
	if winners != 1 {
		t.Fatalf("успешных смен пароля %d, ожидалась ровно одна", winners)
	}

	accepted := 0
	for _, candidate := range []string{firstPassword, secondPassword} {
		if response := env.login(t, env.newClient(t), setupTestLogin, candidate); response.Status == http.StatusOK {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("принято %d новых паролей, ожидался ровно один", accepted)
	}
	if old := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword); old.Status != http.StatusUnauthorized {
		t.Fatalf("старый пароль принят после конкурентной смены: %d", old.Status)
	}
	if active := env.activeSessionCount(t); active != 1 {
		// Разрешён только вход, выполненный после успешной смены.
		t.Fatalf("активных сессий %d, ожидалась 1", active)
	}
}

// TestPasswordChangeRequiresSessionAndCSRF проверяет отказ без сессии, без
// CSRF-заголовка и с неверным CSRF.
func TestPasswordChangeRequiresSessionAndCSRF(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	anonymous := env.newClient(t)
	if response := env.changePasswordAs(t, anonymous, "", setupTestPassword, "another password value"); response.Status != http.StatusUnauthorized {
		t.Fatalf("смена пароля без сессии вернула %d, ожидался 401", response.Status)
	}

	client := env.newClient(t)
	env.loginOK(t, client)
	for label, header := range map[string]string{
		"без заголовка": "",
		"чужой токен":   "not-a-session-csrf",
	} {
		response := env.changePasswordAs(t, client, header, setupTestPassword, "another password value")
		if response.Status != http.StatusForbidden {
			t.Fatalf("%s: код %d, ожидался 403", label, response.Status)
		}
		if body := response.json(t); body["code"] != "csrf_invalid" {
			t.Fatalf("%s: code = %v", label, body["code"])
		}
	}
	if me := env.meAs(t, client); me.Status != http.StatusOK {
		t.Fatalf("сессия отозвана при отказе CSRF: %d", me.Status)
	}

	// Отозванная в базе сессия перестаёт приниматься немедленно, без ожидания
	// абсолютного или бездейственного срока.
	token := sessionCookie(t, env.login(t, env.newClient(t), setupTestLogin, setupTestPassword))
	row := env.readSession(t, token)
	if _, err := env.schema.conn.Exec(testContext(t),
		`UPDATE sessions SET revoked_at = now(), revoked_reason = $2 WHERE id = $1`,
		row.ID, session.RevokedMembershipEnded); err != nil {
		t.Fatalf("не удалось отозвать сессию: %v", err)
	}
	if response := env.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", ""); response.Status != http.StatusUnauthorized {
		t.Fatalf("отозванная сессия вернула %d, ожидался 401", response.Status)
	}
}

// TestChangePasswordRejectedForExportOnly проверяет, что export_only-сессия
// не может менять пароль и не отзывает остальные сессии.
func TestChangePasswordRejectedForExportOnly(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	before := env.readOwner(t)
	env.setAccountPendingDeletion(t, setupTestLogin)

	client := env.newClient(t)
	login, csrfToken := env.loginOK(t, client)
	if body := login.json(t); body["scope"] != "export_only" {
		t.Fatalf("scope = %v, ожидался export_only", body["scope"])
	}

	response := env.changePasswordAs(t, client, csrfToken, setupTestPassword, "another password value")
	if response.Status != http.StatusForbidden {
		t.Fatalf("смена пароля в export_only вернула %d, ожидался 403: %s",
			response.Status, response.string(t))
	}
	if body := response.json(t); body["code"] != "forbidden" {
		t.Fatalf("code = %v, ожидался forbidden", body["code"])
	}
	assertNoSensitiveValues(t, "ответ смены пароля", response.string(t),
		setupTestPassword, "another password value", "$argon2id$")

	if me := env.meAs(t, client); me.Status != http.StatusOK || me.json(t)["scope"] != "export_only" {
		t.Fatalf("сессия export_only после отказа: %d %s", me.Status, me.string(t))
	}
	after := env.readOwner(t)
	if string(after.PasswordHash) != string(before.PasswordHash) {
		t.Fatal("пароль изменён в export_only")
	}
	if retry := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword); retry.Status != http.StatusOK {
		t.Fatalf("старый пароль перестал работать после отказа: %d", retry.Status)
	}
}

// TestChangePasswordAcceptsMaxLengthFourByteRunes проверяет верхнюю границу:
// два пароля по 1024 четырёхбайтовых символа помещаются в тело смены пароля.
func TestChangePasswordAcceptsMaxLengthFourByteRunes(t *testing.T) {
	env := newSetupEnvironment(t)
	current := strings.Repeat("𐍈", password.MaxLength)
	next := strings.Repeat("𐌰", password.MaxLength)
	if len(current) != 4*password.MaxLength || len(next) != 4*password.MaxLength {
		t.Fatalf("подготовлены пароли длиной %d и %d байт", len(current), len(next))
	}

	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, current)
	if setupResponse.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", setupResponse.Status, setupResponse.string(t))
	}

	client := env.newClient(t)
	login := env.login(t, client, setupTestLogin, current)
	if login.Status != http.StatusOK {
		t.Fatalf("вход с паролем из 1024 четырёхбайтовых символов вернул %d: %s",
			login.Status, login.string(t))
	}
	csrfToken, _ := login.json(t)["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatalf("вход не выдал CSRF сессии: %s", login.string(t))
	}

	changed := env.changePasswordAs(t, client, csrfToken, current, next)
	if changed.Status != http.StatusOK {
		t.Fatalf("смена пароля с двумя 1024-символьными паролями вернула %d: %s",
			changed.Status, changed.string(t))
	}
	if body := changed.json(t); body["status"] != "password_changed" {
		t.Fatalf("status = %v", body["status"])
	}

	fresh := env.newClient(t)
	if response := env.login(t, fresh, setupTestLogin, next); response.Status != http.StatusOK {
		t.Fatalf("вход с новым паролем вернул %d: %s", response.Status, response.string(t))
	}
}
