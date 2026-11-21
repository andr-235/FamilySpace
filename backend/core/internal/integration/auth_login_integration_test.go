//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/auth"
	"github.com/andr-235/familyspace/core/internal/password"
)

// TestLoginCreatesServerSession проверяет успешный вход после настройки,
// cookie и хранение только SHA-256 токенов на реальной PostgreSQL.
func TestLoginCreatesServerSession(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupToken := sessionCookie(t, setupResponse)

	client := env.newClient(t)
	loginResponse, csrfToken := env.loginOK(t, client)
	loginToken := sessionCookie(t, loginResponse)

	if loginToken == setupToken {
		t.Fatal("вход переиспользовал токен сессии первоначальной настройки")
	}
	if body := loginResponse.string(t); bodyContains(loginResponse, loginToken) {
		t.Fatalf("тело ответа содержит сырой токен сессии: %s", body)
	}
	assertNoSensitiveValues(t, "ответ входа", loginResponse.string(t),
		setupTestPassword, "$argon2id$", loginToken)
	if cache := loginResponse.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}

	body := loginResponse.json(t)
	accountValue, _ := body["account"].(map[string]any)
	if accountValue["login"] != setupTestLogin || accountValue["state"] != "active" {
		t.Fatalf("account = %v", accountValue)
	}
	if body["scope"] != "full" {
		t.Fatalf("scope = %v, ожидался full", body["scope"])
	}
	membership, _ := body["membership"].(map[string]any)
	if membership["role"] != "owner" || membership["slot"] != float64(1) {
		t.Fatalf("membership = %v", membership)
	}
	space, _ := body["space"].(map[string]any)
	if space["state"] != "active" {
		t.Fatalf("space = %v", space)
	}
	if _, ok := accountValue["password_hash"]; ok {
		t.Fatal("ответ содержит password_hash")
	}

	cookies := loginResponse.Header.Values("Set-Cookie")
	joined := strings.Join(cookies, "\n")
	if !strings.Contains(joined, "fs_session=") || !strings.Contains(joined, "HttpOnly") ||
		!strings.Contains(joined, "SameSite=Lax") || !strings.Contains(joined, "Path=/") ||
		strings.Contains(joined, "Domain=") || strings.Contains(joined, "Secure") {
		t.Fatalf("атрибуты cookie сессии неверны: %v", cookies)
	}
	if !strings.Contains(joined, "Max-Age="+strconv.Itoa(int((30*24*time.Hour)/time.Second))) {
		t.Fatalf("cookie не содержит абсолютный срок 30 дней: %v", cookies)
	}

	row := env.readSession(t, loginToken)
	if !bytes.Equal(row.TokenHash, hashBytes(loginToken)) {
		t.Fatal("в sessions сохранён не SHA-256 токена")
	}
	if !bytes.Equal(row.CSRFTokenHash, hashBytes(csrfToken)) {
		t.Fatal("в sessions сохранён не SHA-256 CSRF-токена")
	}
	if row.Scope != "full" || row.Revoked {
		t.Fatalf("session scope=%q revoked=%t", row.Scope, row.Revoked)
	}
	if !row.LastSeenAt.Equal(row.CreatedAt) {
		t.Fatalf("last_seen_at=%s, created_at=%s", row.LastSeenAt, row.CreatedAt)
	}
	if row.AbsoluteExpiresAt.Sub(row.CreatedAt) != 30*24*time.Hour {
		t.Fatalf("абсолютный срок = %s", row.AbsoluteExpiresAt.Sub(row.CreatedAt))
	}

	if count := env.sessionCount(t); count != 2 {
		t.Fatalf("sessions=%d, ожидалось 2 (настройка и вход)", count)
	}
	var rawTokenRows int
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(loginToken)).Scan(&rawTokenRows); err != nil {
		t.Fatalf("не удалось проверить отсутствие сырого токена: %v", err)
	}
	if rawTokenRows != 0 {
		t.Fatal("в sessions найден сырой токен")
	}

	me := env.meAs(t, client)
	if me.Status != http.StatusOK {
		t.Fatalf("GET /v1/me вернул %d: %s", me.Status, me.string(t))
	}
	if got := me.json(t)["scope"]; got != "full" {
		t.Fatalf("/v1/me scope = %v", got)
	}
	assertNoSensitiveValues(t, "ответ /v1/me", me.string(t), loginToken, csrfToken, "$argon2id$")

	secondClient := env.newClient(t)
	secondResponse, _ := env.loginOK(t, secondClient)
	secondToken := sessionCookie(t, secondResponse)
	if secondToken == loginToken {
		t.Fatal("повторный вход переиспользовал токен")
	}
	if count := env.sessionCount(t); count != 3 {
		t.Fatalf("sessions=%d после второго входа, ожидалось 3", count)
	}
}

// TestLoginRejectsInvalidCredentials проверяет одинаковый отказ для неверного
// пароля, несуществующего логина и недопустимого формата без создания сессии.
func TestLoginRejectsInvalidCredentials(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	before := env.sessionCount(t)

	wrong := env.login(t, env.newClient(t), setupTestLogin, "wrong password value")
	unknown := env.login(t, env.newClient(t), "ghost", setupTestPassword)
	invalid := env.login(t, env.newClient(t), "a", setupTestPassword)

	for label, response := range map[string]setupResponse{
		"неверный пароль":      wrong,
		"несуществующий логин": unknown,
		"недопустимый логин":   invalid,
	} {
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("%s: код %d, ожидался 401: %s", label, response.Status, response.string(t))
		}
		body := response.json(t)
		if body["code"] != "invalid_credentials" {
			t.Fatalf("%s: code = %v", label, body["code"])
		}
		if body["message"] != "неверный логин или пароль" {
			t.Fatalf("%s: message = %v", label, body["message"])
		}
		assertNoSensitiveValues(t, label, response.string(t), setupTestPassword, "$argon2id$")
	}

	if after := env.sessionCount(t); after != before {
		t.Fatalf("неуспешный вход создал сессию: было %d, стало %d", before, after)
	}
}

// TestLoginRejectsDeletedAccount проверяет, что после фактической очистки
// аккаунт больше не принимается.
func TestLoginRejectsDeletedAccount(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	accountID, _ := env.insertSecondActiveMember(t, "ghost")
	hash, err := password.Hash(setupTestPassword)
	if err != nil {
		t.Fatalf("password.Hash() вернул ошибку: %v", err)
	}
	if _, err := env.schema.conn.Exec(testContext(t),
		`UPDATE accounts SET password_hash = $2 WHERE id = $1`, accountID, hash); err != nil {
		t.Fatalf("не удалось задать пароль тестовому аккаунту: %v", err)
	}
	env.deleteAccountByLogin(t, "ghost")

	response := env.login(t, env.newClient(t), "ghost", setupTestPassword)
	if response.Status != http.StatusUnauthorized {
		t.Fatalf("вход удалённого аккаунта вернул %d, ожидался 401: %s",
			response.Status, response.string(t))
	}
	if response.json(t)["code"] != "invalid_credentials" {
		t.Fatalf("code = %v", response.json(t)["code"])
	}
}

// TestPendingDeletionLoginIsExportOnly проверяет, что аккаунт в
// pending_deletion получает только export_only и не видит пространство.
func TestPendingDeletionLoginIsExportOnly(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	// Полная сессия, выданная до перехода в pending_deletion, при следующей
	// проверке тоже становится export_only.
	oldClient := env.newClient(t)
	oldResponse, _ := env.loginOK(t, oldClient)
	oldToken := sessionCookie(t, oldResponse)
	env.setAccountPendingDeletion(t, setupTestLogin)
	if me := env.requestWithCookie(t, http.MethodGet, "/v1/me", oldToken, "", ""); me.Status != http.StatusOK {
		t.Fatalf("старая сессия после pending_deletion вернула %d: %s", me.Status, me.string(t))
	} else if me.json(t)["scope"] != "export_only" || me.json(t)["membership"] != nil {
		t.Fatalf("старая сессия не стала export_only: %s", me.string(t))
	}

	client := env.newClient(t)
	response, _ := env.loginOK(t, client)
	token := sessionCookie(t, response)
	body := response.json(t)
	if body["scope"] != "export_only" {
		t.Fatalf("scope = %v, ожидался export_only", body["scope"])
	}
	if body["membership"] != nil || body["space"] != nil {
		t.Fatalf("export_only раскрывает членство или пространство: %v", body)
	}
	access, _ := body["access"].(map[string]any)
	if access["state"] != "pending_deletion" {
		t.Fatalf("access = %v", access)
	}

	row := env.readSession(t, token)
	if row.Scope != "export_only" {
		t.Fatalf("scope сессии = %q, ожидался export_only", row.Scope)
	}

	// Сессия, выданная до перехода в pending_deletion, при проверке тоже
	// становится export_only и не показывает членство.
	me := env.meAs(t, client)
	if me.Status != http.StatusOK || me.json(t)["scope"] != "export_only" {
		t.Fatalf("/v1/me после pending_deletion: %d %s", me.Status, me.string(t))
	}
	if me.json(t)["membership"] != nil {
		t.Fatalf("/v1/me export_only содержит членство: %s", me.string(t))
	}
}

// TestAccountWithoutMembershipLoginIsExportOnly проверяет, что активный
// аккаунт без действующего членства не получает доступ к пространству.
func TestAccountWithoutMembershipLoginIsExportOnly(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	env.endMembershipByLogin(t, setupTestLogin)

	client := env.newClient(t)
	response, _ := env.loginOK(t, client)
	body := response.json(t)
	if body["scope"] != "export_only" {
		t.Fatalf("scope = %v, ожидался export_only", body["scope"])
	}
	if body["membership"] != nil || body["space"] != nil {
		t.Fatalf("аккаунт без членства получил доступ к пространству: %v", body)
	}
	if me := env.meAs(t, client); me.Status != http.StatusOK || me.json(t)["scope"] != "export_only" {
		t.Fatalf("/v1/me без членства: %d %s", me.Status, me.string(t))
	}
}

// TestLoginDoesNotSurviveConcurrentPasswordChange проверяет, что вход,
// прочитавший старый хеш пароля, не создаёт сессию после смены пароля.
//
// Транзакция удерживает строку аккаунта и таблицу sessions, но не фиксирует
// новый хеш. Вход обязан увидеть старый зафиксированный хеш, проверить пароль
// и заблокироваться на строке аккаунта до commit. Если он доходит до INSERT
// sessions, блокировка аккаунта не удерживается и сессия переживёт отзыв.
func TestLoginDoesNotSurviveConcurrentPasswordChange(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	before := env.sessionCount(t)
	owner := env.readOwner(t)

	nextHash, err := password.Hash("replacement password value")
	if err != nil {
		t.Fatalf("password.Hash() вернул ошибку: %v", err)
	}

	ctx := testContext(t)
	tx, err := env.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("не удалось начать транзакцию смены пароля: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE sessions IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatalf("не удалось заблокировать sessions: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE accounts
		SET password_hash = $2, password_changed_at = now()
		WHERE id = $1`, owner.AccountID, nextHash,
	); err != nil {
		t.Fatalf("не удалось обновить пароль в транзакции: %v", err)
	}

	loginCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := env.authService.Login(loginCtx, owner.AccountLogin, setupTestPassword)
		result <- err
	}()

	// pg_locks не показывает, на каком ресурсе ждёт backend, поэтому ожидание
	// распознаётся по тексту запроса в pg_stat_activity: вход обязан ждать на
	// блокирующем чтении строки аккаунта, а не на вставке сессии.
	waitingFor := func(fragment string) int {
		var count int
		if err := env.schema.conn.QueryRow(ctx, `
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND pid <> pg_backend_pid()
			  AND state = 'active'
			  AND wait_event_type = 'Lock'
			  AND query LIKE $1`, fragment).Scan(&count); err != nil {
			t.Fatalf("не удалось прочитать pg_stat_activity: %v", err)
		}
		return count
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case err := <-result:
			t.Fatalf("вход завершился до commit смены пароля: %v", err)
		default:
		}
		if waitingFor("%FOR SHARE OF a%") > 0 {
			break
		}
		if waitingFor("%INSERT INTO sessions%") > 0 {
			t.Fatal("вход дошёл до INSERT sessions, не удержав блокировку аккаунта")
		}
		if time.Now().After(deadline) {
			t.Fatal("вход не встал в ожидание блокировки строки аккаунта")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("не удалось зафиксировать смену пароля: %v", err)
	}

	select {
	case err := <-result:
		if !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("вход вернул %v, ожидался ErrInvalidCredentials", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("вход не завершился после commit смены пароля")
	}

	if after := env.sessionCount(t); after != before {
		t.Fatalf("неуспешный вход создал сессию: было %d, стало %d", before, after)
	}
}

func hashBytes(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}
