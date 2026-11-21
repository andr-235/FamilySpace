//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/recovery"
)

// TestSetupIssuesTenRecoveryCodesOnce проверяет первичную одноразовую выдачу:
// ровно десять кодов, только SHA-256 в базе, отсутствие кодов в журнале и
// невозможность получить набор повторно после настройки.
func TestSetupIssuesTenRecoveryCodesOnce(t *testing.T) {
	env := newSetupEnvironment(t)
	response := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	if response.Status != http.StatusCreated {
		t.Fatalf("POST /v1/setup вернул %d: %s", response.Status, response.string(t))
	}
	codes := setupCodes(t, response)
	if len(codes) != recovery.CodeCount {
		t.Fatalf("получено %d кодов, ожидалось %d", len(codes), recovery.CodeCount)
	}

	if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	if count := env.count(t, "recovery_codes"); count != recovery.CodeCount {
		t.Fatalf("в базе %d кодов, ожидалось %d", count, recovery.CodeCount)
	}

	seen := make(map[string]struct{}, recovery.CodeCount)
	for _, code := range codes {
		canonical, ok := recovery.Canonicalize(code)
		if !ok || len(canonical) != recovery.CodeLength {
			t.Fatalf("код %q не является Crockford Base32 длиной 20", code)
		}
		if _, exists := seen[canonical]; exists {
			t.Fatalf("набор содержит дубликат %q", canonical)
		}
		seen[canonical] = struct{}{}

		hash, ok := recovery.HashInput(code)
		if !ok {
			t.Fatalf("HashInput отклонил выданный код %q", code)
		}
		if countRows(t, testContext(t), env.schema.conn,
			`SELECT count(*) FROM recovery_codes WHERE code_hash = $1`, hash) != 1 {
			t.Fatalf("в базе нет хеша выданного кода")
		}
		if countRows(t, testContext(t), env.schema.conn,
			`SELECT count(*) FROM recovery_codes WHERE code_hash = convert_to($1, 'UTF8')`, code) != 0 {
			t.Fatalf("в базе найден открытый код")
		}
	}

	var minLength, maxLength int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT min(octet_length(code_hash)), max(octet_length(code_hash))
		FROM recovery_codes`).Scan(&minLength, &maxLength); err != nil {
		t.Fatalf("не удалось проверить длину хешей: %v", err)
	}
	if minLength != 32 || maxLength != 32 {
		t.Fatalf("длина хешей %d..%d, ожидалось 32", minLength, maxLength)
	}

	logs := env.logs.String()
	for _, code := range codes {
		assertNoSensitiveValues(t, "журнал настройки", logs, code, setupTestPassword)
	}
	assertNoSensitiveValues(t, "ответ настройки", response.string(t), setupTestPassword)

	// Повторный запрос не возвращает тот же набор: мастер уже закрыт.
	repeated := env.post(t, "/v1/setup", "{}")
	if repeated.Status != http.StatusNotFound {
		t.Fatalf("повторный POST /v1/setup вернул %d, ожидался 404: %s",
			repeated.Status, repeated.string(t))
	}
	if count := env.count(t, "recovery_codes"); count != recovery.CodeCount {
		t.Fatalf("повторный запрос изменил число кодов: %d", count)
	}
	if bodyContains(repeated, codes[0]) {
		t.Fatal("повторный ответ содержит прежний код")
	}
}

// TestRecoveryVerifyConsumesCodeAndRevokesSessions проверяет одноразовое
// погашение кода, отзыв всех сессий и создание grant на 15 минут.
func TestRecoveryVerifyConsumesCodeAndRevokesSessions(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupToken := sessionCookie(t, setupResponse)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	loginResponse, _ := env.loginOK(t, client)
	loginToken := sessionCookie(t, loginResponse)

	csrfToken := env.fetchAuthCSRF(t, client)
	verify := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verify.Status != http.StatusOK {
		t.Fatalf("POST /v1/auth/recovery/verify вернул %d: %s", verify.Status, verify.string(t))
	}
	if cache := verify.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
	}
	grantToken := recoveryCookie(t, verify)
	if grantToken == "" {
		t.Fatal("ответ не содержит recovery grant")
	}
	grantCookies := strings.Join(verify.Header.Values("Set-Cookie"), "\n")
	for _, attribute := range []string{
		"Path=" + httpapi.RecoveryCookiePath,
		"HttpOnly",
		"SameSite=Lax",
		"Max-Age=900",
	} {
		if !strings.Contains(grantCookies, attribute) {
			t.Fatalf("grant cookie без атрибута %s: %s", attribute, grantCookies)
		}
	}
	assertNoSensitiveValues(t, "ответ проверки кода", verify.string(t),
		setupTestLogin, setupTestName, setupTestPassword, grantToken)

	for label, token := range map[string]string{
		"setup-сессия": setupToken,
		"сессия входа": loginToken,
	} {
		reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", token, "", "")
		if reply.Status != http.StatusUnauthorized {
			t.Fatalf("%s после использования кода вернула %d, ожидался 401: %s",
				label, reply.Status, reply.string(t))
		}
	}
	if active := env.activeSessionCount(t); active != 0 {
		t.Fatalf("после использования кода осталось %d активных сессий", active)
	}

	var usedAt *time.Time
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT used_at FROM recovery_codes
		WHERE code_hash = $1`, mustHash(t, codes[0])).Scan(&usedAt); err != nil {
		t.Fatalf("не удалось прочитать использованный код: %v", err)
	}
	if usedAt == nil {
		t.Fatal("код не помечен использованным")
	}

	var (
		tokenHash []byte
		state     string
		expiresAt time.Time
	)
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT token_hash, state, expires_at FROM recovery_grants`).Scan(
		&tokenHash, &state, &expiresAt); err != nil {
		t.Fatalf("не удалось прочитать recovery grant: %v", err)
	}
	if len(tokenHash) != 32 || state != "active" {
		t.Fatalf("grant: длина хеша %d, state %q", len(tokenHash), state)
	}
	remaining := time.Until(expiresAt)
	if remaining <= 14*time.Minute || remaining > 15*time.Minute+time.Minute {
		t.Fatalf("срок grant %s, ожидалось около 15 минут", remaining)
	}

	// Только grant не является сессией.
	onlyGrant := env.getWithCookies(t, map[string]string{
		httpapi.RecoveryCookieName: grantToken,
	}, "/v1/me")
	if onlyGrant.Status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/me только с grant вернул %d, ожидался 401", onlyGrant.Status)
	}

	// Повторное использование того же кода отклоняется.
	replay := env.verifyRecovery(t, client, csrfToken, codes[0])
	if replay.Status != http.StatusUnauthorized {
		t.Fatalf("повторный код вернул %d, ожидался 401: %s", replay.Status, replay.string(t))
	}
	if count := env.count(t, "recovery_grants"); count != 1 {
		t.Fatalf("grant создан %d раз, ожидался 1", count)
	}
}

// TestRecoveryVerifyConcurrentSingleUse проверяет два одновременных запроса с
// одним кодом на реальной PostgreSQL: успешен только один.
func TestRecoveryVerifyConcurrentSingleUse(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)

	first := env.newClient(t)
	second := env.newClient(t)
	firstCSRF := env.fetchAuthCSRF(t, first)
	secondCSRF := env.fetchAuthCSRF(t, second)

	var (
		waitGroup sync.WaitGroup
		mutex     sync.Mutex
		statuses  = make([]int, 0, 2)
	)
	for _, attempt := range []struct {
		client *http.Client
		csrf   string
	}{{first, firstCSRF}, {second, secondCSRF}} {
		attempt := attempt
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			body, err := json.Marshal(map[string]string{
				"csrf_token": attempt.csrf,
				"code":       codes[0],
			})
			if err != nil {
				t.Errorf("тело не собрано: %v", err)
				return
			}
			response := env.postAs(t, attempt.client, "/v1/auth/recovery/verify", string(body), "")
			mutex.Lock()
			defer mutex.Unlock()
			statuses = append(statuses, response.Status)
		}()
	}
	waitGroup.Wait()

	successes := 0
	rejections := 0
	for _, status := range statuses {
		switch status {
		case http.StatusOK:
			successes++
		case http.StatusUnauthorized:
			rejections++
		default:
			t.Fatalf("неожиданный статус конкурентной проверки: %d", status)
		}
	}
	if successes != 1 || rejections != 1 {
		t.Fatalf("успехов %d, отказов %d; ожидалось 1 и 1", successes, rejections)
	}
	if count := env.count(t, "recovery_grants"); count != 1 {
		t.Fatalf("grant создан %d раз, ожидался 1", count)
	}
	var used int
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT count(*) FROM recovery_codes WHERE used_at IS NOT NULL`).Scan(&used); err != nil {
		t.Fatalf("не удалось проверить погашение: %v", err)
	}
	if used != 1 {
		t.Fatalf("погашено кодов %d, ожидался 1", used)
	}
}

// TestRecoveryRateLimit проверяет 5 попыток за 15 минут, Retry-After,
// игнорирование X-Forwarded-For и восстановление после окна.
func TestRecoveryRateLimit(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	for attempt := 0; attempt < httpapi.RecoveryAttemptLimit; attempt++ {
		response := env.verifyRecovery(t, client, csrfToken, "not-a-valid-recovery-code")
		if response.Status != http.StatusUnauthorized {
			t.Fatalf("попытка %d вернула %d, ожидался 401: %s",
				attempt+1, response.Status, response.string(t))
		}
	}

	blocked := env.verifyRecovery(t, client, csrfToken, "not-a-valid-recovery-code")
	if blocked.Status != http.StatusTooManyRequests {
		t.Fatalf("шестая попытка вернула %d, ожидался 429: %s", blocked.Status, blocked.string(t))
	}
	if blocked.Header.Get("Retry-After") == "" {
		t.Fatal("429 не содержит Retry-After")
	}

	// Поддельный X-Forwarded-For не создаёт отдельное окно.
	request, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/auth/recovery/verify",
		strings.NewReader(`{"csrf_token":"`+csrfToken+`","code":"not-a-valid-recovery-code"}`))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	request.Host = setupTestHost
	request.Header.Set("Origin", setupTestOrigin)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", "203.0.113.10")
	proxied := env.do(t, client, request)
	if proxied.Status != http.StatusTooManyRequests {
		t.Fatalf("запрос с X-Forwarded-For вернул %d, ожидался 429", proxied.Status)
	}

	env.clock.Advance(httpapi.RecoveryAttemptWindow)
	afterWindow := env.verifyRecovery(t, client, csrfToken, "not-a-valid-recovery-code")
	if afterWindow.Status != http.StatusUnauthorized {
		t.Fatalf("после окна попытка вернула %d, ожидался 401: %s",
			afterWindow.Status, afterWindow.string(t))
	}
}

func mustHash(t *testing.T, code string) []byte {
	t.Helper()
	hash, ok := recovery.HashInput(code)
	if !ok {
		t.Fatalf("код %q не канонизируется", code)
	}
	return hash
}

// TestRecoveryVerifyRequiresCSRFOriginAndJSON проверяет общие требования к
// изменяющим запросам.
func TestRecoveryVerifyRequiresCSRFOriginAndJSON(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	client := env.newClient(t)

	body := `{"csrf_token":"token","code":"not-a-code"}`
	withoutOrigin, err := http.NewRequest(http.MethodPost,
		env.server.URL+"/v1/auth/recovery/verify", strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	withoutOrigin.Host = setupTestHost
	withoutOrigin.Header.Set("Content-Type", "application/json")
	if response := env.do(t, client, withoutOrigin); response.Status != http.StatusForbidden {
		t.Fatalf("без Origin вернул %d, ожидался 403", response.Status)
	}

	wrongOrigin, err := http.NewRequest(http.MethodPost,
		env.server.URL+"/v1/auth/recovery/verify", strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	wrongOrigin.Host = setupTestHost
	wrongOrigin.Header.Set("Origin", "http://evil.example")
	wrongOrigin.Header.Set("Content-Type", "application/json")
	if response := env.do(t, client, wrongOrigin); response.Status != http.StatusForbidden {
		t.Fatalf("чужой Origin вернул %d, ожидался 403", response.Status)
	}

	wrongType, err := http.NewRequest(http.MethodPost,
		env.server.URL+"/v1/auth/recovery/verify", strings.NewReader(body))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	wrongType.Host = setupTestHost
	wrongType.Header.Set("Origin", setupTestOrigin)
	wrongType.Header.Set("Content-Type", "text/plain")
	if response := env.do(t, client, wrongType); response.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain вернул %d, ожидался 415", response.Status)
	}

	if response := env.postAs(t, client, "/v1/auth/recovery/verify", body, ""); response.Status != http.StatusForbidden {
		t.Fatalf("без CSRF-cookie вернул %d, ожидался 403", response.Status)
	}
}

// TestRecoveryPasswordRequiresGrantAndCSRF проверяет, что grant сам по себе не
// принимается и CSRF обязателен.
func TestRecoveryPasswordRequiresGrantAndCSRF(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)

	body := `{"csrf_token":"` + csrfToken + `","new_password":"another password value"}`
	response := env.postAs(t, client, "/v1/auth/recovery/password", body, "")
	if response.Status != http.StatusUnauthorized {
		t.Fatalf("без grant вернул %d, ожидался 401: %s", response.Status, response.string(t))
	}
	old := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword)
	if old.Status != http.StatusOK {
		t.Fatalf("пароль изменился без grant: вход вернул %d", old.Status)
	}
}
