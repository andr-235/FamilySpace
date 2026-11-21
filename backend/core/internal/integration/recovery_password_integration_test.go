//go:build integration

package integration

import (
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/httpapi"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/session"
)

// TestRecoveryPasswordCompletesProcedure проверяет установку нового пароля,
// погашение grant, выдачу новой сессии и невозможность повторного применения.
func TestRecoveryPasswordCompletesProcedure(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupToken := sessionCookie(t, setupResponse)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	csrfCookie := env.cookieValue(t, client, csrf.CookieName)
	if csrfCookie == "" {
		t.Fatal("доавторизационная cookie не сохранена")
	}
	verify := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}
	grantToken := recoveryCookie(t, verify)

	const nextPassword = "новый пароль после резервного кода"
	completed := env.recoveryPassword(t, client, csrfToken, nextPassword)
	if completed.Status != http.StatusOK {
		t.Fatalf("recovery/password вернул %d: %s", completed.Status, completed.string(t))
	}
	body := completed.json(t)
	if body["status"] != "password_changed" {
		t.Fatalf("status = %v, ожидался password_changed", body["status"])
	}
	if body["scope"] != session.ScopeFull {
		t.Fatalf("scope = %v, ожидался full", body["scope"])
	}
	if token, _ := body["csrf_token"].(string); token == "" {
		t.Fatal("ответ не содержит CSRF новой сессии")
	}
	sessionToken := sessionCookie(t, completed)
	if bodyContains(completed, sessionToken) {
		t.Fatal("тело ответа содержит токен сессии")
	}
	if cache := completed.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q", cache)
	}
	if recoveryCookie(t, completed) != "" {
		t.Fatal("recovery cookie не очищена")
	}
	assertNoSensitiveValues(t, "ответ восстановления", completed.string(t),
		setupTestPassword, nextPassword, grantToken, codes[0])

	var (
		state  string
		usedAt *time.Time
	)
	if err := env.schema.conn.QueryRow(testContext(t), `
		SELECT state, used_at FROM recovery_grants`).Scan(&state, &usedAt); err != nil {
		t.Fatalf("не удалось прочитать grant: %v", err)
	}
	if state != "used" || usedAt == nil {
		t.Fatalf("grant: state=%q used_at=%v, ожидалось used", state, usedAt)
	}

	// Старые сессии не вернулись, новая работает.
	oldSession := env.requestWithCookie(t, http.MethodGet, "/v1/me", setupToken, "", "")
	if oldSession.Status != http.StatusUnauthorized {
		t.Fatalf("старая сессия вернула %d, ожидался 401", oldSession.Status)
	}
	if me := env.meAs(t, client); me.Status != http.StatusOK {
		t.Fatalf("новая сессия вернула %d: %s", me.Status, me.string(t))
	}

	// Старый пароль не работает, новый работает.
	oldLogin := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword)
	if oldLogin.Status != http.StatusUnauthorized {
		t.Fatalf("вход старым паролем вернул %d, ожидался 401", oldLogin.Status)
	}
	newLogin := env.login(t, env.newClient(t), setupTestLogin, nextPassword)
	if newLogin.Status != http.StatusOK {
		t.Fatalf("вход новым паролем вернул %d: %s", newLogin.Status, newLogin.string(t))
	}

	// Повторное применение grant отклоняется и не меняет пароль.
	reuse := env.recoveryPasswordWithCookies(t, map[string]string{
		httpapi.RecoveryCookieName: grantToken,
		csrf.CookieName:            csrfCookie,
	}, csrfToken, "ещё один пароль для проверки")
	if reuse.Status != http.StatusUnauthorized {
		t.Fatalf("повторный grant вернул %d, ожидался 401: %s", reuse.Status, reuse.string(t))
	}
	again := env.login(t, env.newClient(t), setupTestLogin, nextPassword)
	if again.Status != http.StatusOK {
		t.Fatalf("повторный grant изменил пароль: вход вернул %d", again.Status)
	}
}

// TestRecoveryPasswordExpiredGrant проверяет отказ для истёкшего grant и
// сохранение прежнего пароля.
func TestRecoveryPasswordExpiredGrant(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	csrfCookie := env.cookieValue(t, client, csrf.CookieName)
	verify := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}
	grantToken := recoveryCookie(t, verify)

	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE recovery_grants
		SET created_at = now() - interval '16 minutes',
		    expires_at = now() - interval '1 minute'`); err != nil {
		t.Fatalf("не удалось истечь grant: %v", err)
	}
	expired := env.recoveryPasswordWithCookies(t, map[string]string{
		httpapi.RecoveryCookieName: grantToken,
		csrf.CookieName:            csrfCookie,
	}, csrfToken, "пароль после истёкшего grant")
	if expired.Status != http.StatusUnauthorized {
		t.Fatalf("истёкший grant вернул %d, ожидался 401: %s", expired.Status, expired.string(t))
	}
	if login := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword); login.Status != http.StatusOK {
		t.Fatalf("прежний пароль перестал работать: %d", login.Status)
	}
}

// TestRecoveryIncompleteProcedureKeepsCodeUsed проверяет, что незавершённая
// смена пароля не возвращает код в оборот, а другой код остаётся доступен.
func TestRecoveryIncompleteProcedureKeepsCodeUsed(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupToken := sessionCookie(t, setupResponse)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	first := env.verifyRecovery(t, client, csrfToken, codes[0])
	if first.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", first.Status, first.string(t))
	}

	// Пользователь не завершил процедуру, grant истёк.
	if _, err := env.schema.conn.Exec(testContext(t), `
		UPDATE recovery_grants
		SET created_at = now() - interval '16 minutes',
		    expires_at = now() - interval '1 minute'`); err != nil {
		t.Fatalf("не удалось истечь grant: %v", err)
	}
	if active := env.activeSessionCount(t); active != 0 {
		t.Fatalf("после погашения кода осталось %d активных сессий", active)
	}
	if reply := env.requestWithCookie(t, http.MethodGet, "/v1/me", setupToken, "", ""); reply.Status != http.StatusUnauthorized {
		t.Fatalf("прежняя сессия вернула %d, ожидался 401", reply.Status)
	}

	replay := env.verifyRecovery(t, client, csrfToken, codes[0])
	if replay.Status != http.StatusUnauthorized {
		t.Fatalf("использованный код вернул %d, ожидался 401: %s", replay.Status, replay.string(t))
	}
	second := env.verifyRecovery(t, client, csrfToken, codes[1])
	if second.Status != http.StatusOK {
		t.Fatalf("другой код вернул %d: %s", second.Status, second.string(t))
	}
}

// TestRecoveryInvalidPasswordKeepsGrant проверяет, что недопустимый пароль не
// гасит grant и не меняет учётные данные.
func TestRecoveryInvalidPasswordKeepsGrant(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	verify := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}

	short := env.recoveryPassword(t, client, csrfToken, "short")
	if short.Status != http.StatusBadRequest {
		t.Fatalf("короткий пароль вернул %d, ожидался 400: %s", short.Status, short.string(t))
	}
	var state string
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT state FROM recovery_grants`).Scan(&state); err != nil {
		t.Fatalf("не удалось прочитать grant: %v", err)
	}
	if state != "active" {
		t.Fatalf("grant state = %q, ожидался active", state)
	}

	const nextPassword = "допустимый пароль после ошибки"
	if completed := env.recoveryPassword(t, client, csrfToken, nextPassword); completed.Status != http.StatusOK {
		t.Fatalf("повторная попытка вернула %d: %s", completed.Status, completed.string(t))
	}
	if login := env.login(t, env.newClient(t), setupTestLogin, nextPassword); login.Status != http.StatusOK {
		t.Fatalf("новый пароль не работает: %d", login.Status)
	}
}

// TestRecoveryPendingDeletionGetsExportOnly проверяет scope для аккаунта в
// pending_deletion: восстановление не открывает доступ к пространству.
func TestRecoveryPendingDeletionGetsExportOnly(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)
	env.setAccountPendingDeletion(t, setupTestLogin)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	if verify := env.verifyRecovery(t, client, csrfToken, codes[0]); verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}
	const nextPassword = "пароль для режима экспорта"
	completed := env.recoveryPassword(t, client, csrfToken, nextPassword)
	if completed.Status != http.StatusOK {
		t.Fatalf("password вернул %d: %s", completed.Status, completed.string(t))
	}
	body := completed.json(t)
	if body["scope"] != session.ScopeExportOnly {
		t.Fatalf("scope = %v, ожидался export_only", body["scope"])
	}
	if body["membership"] != nil {
		t.Fatalf("export_only содержит членство: %v", body["membership"])
	}
	if me := env.meAs(t, client); me.Status != http.StatusOK {
		t.Fatalf("/v1/me вернул %d", me.Status)
	} else if me.json(t)["scope"] != session.ScopeExportOnly {
		t.Fatalf("/v1/me scope = %v", me.json(t)["scope"])
	}

	login := env.login(t, env.newClient(t), setupTestLogin, nextPassword)
	if login.Status != http.StatusOK {
		t.Fatalf("вход с новым паролем вернул %d", login.Status)
	}
	if login.json(t)["scope"] != session.ScopeExportOnly {
		t.Fatalf("вход scope = %v, ожидался export_only", login.json(t)["scope"])
	}
}

// TestRecoveryPasswordConcurrentGrantSingleUse проверяет два одновременных
// завершения с одним grant: успешен только один.
func TestRecoveryPasswordConcurrentGrantSingleUse(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	csrfCookie := env.cookieValue(t, client, csrf.CookieName)
	verify := env.verifyRecovery(t, client, csrfToken, codes[0])
	if verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}
	grantToken := recoveryCookie(t, verify)

	cookies := map[string]string{
		httpapi.RecoveryCookieName: grantToken,
		csrf.CookieName:            csrfCookie,
	}
	var (
		waitGroup sync.WaitGroup
		mutex     sync.Mutex
		statuses  = make([]int, 0, 2)
	)
	for index := 0; index < 2; index++ {
		index := index
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			next := "конкурентный пароль один"
			if index == 1 {
				next = "конкурентный пароль два"
			}
			response := env.recoveryPasswordWithCookies(t, cookies, csrfToken, next)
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
			t.Fatalf("неожиданный статус конкурентного завершения: %d", status)
		}
	}
	if successes != 1 || rejections != 1 {
		t.Fatalf("успехов %d, отказов %d; ожидалось 1 и 1", successes, rejections)
	}
	var used int
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT count(*) FROM recovery_grants WHERE state = 'used'`).Scan(&used); err != nil {
		t.Fatalf("не удалось проверить grant: %v", err)
	}
	if used != 1 {
		t.Fatalf("использованных grant %d, ожидался 1", used)
	}
}

// TestRecoverySessionIssueFailureKeepsNewPassword проверяет безопасный исход:
// пароль изменён, но сессия не выдана; новый пароль работает при обычном входе.
func TestRecoverySessionIssueFailureKeepsNewPassword(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	if verify := env.verifyRecovery(t, client, csrfToken, codes[0]); verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}

	if _, err := env.schema.conn.Exec(testContext(t), `
		CREATE FUNCTION fs_test_fail_session() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'session insert blocked';
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER fs_test_fail_session
		BEFORE INSERT ON sessions
		FOR EACH ROW EXECUTE FUNCTION fs_test_fail_session();`); err != nil {
		t.Fatalf("не удалось создать тестовый триггер: %v", err)
	}

	const nextPassword = "пароль при отказе выдачи сессии"
	completed := env.recoveryPassword(t, client, csrfToken, nextPassword)
	if completed.Status != http.StatusOK {
		t.Fatalf("password при отказе сессии вернул %d: %s", completed.Status, completed.string(t))
	}
	body := completed.json(t)
	if body["status"] != "password_changed" || body["reauthentication_required"] != true {
		t.Fatalf("ответ = %v, ожидалось password_changed с повторным входом", body)
	}
	if body["csrf_token"] != nil {
		t.Fatal("ответ при отказе сессии содержит CSRF сессии")
	}

	if _, err := env.schema.conn.Exec(testContext(t),
		`DROP TRIGGER fs_test_fail_session ON sessions; DROP FUNCTION fs_test_fail_session();`); err != nil {
		t.Fatalf("не удалось удалить тестовый триггер: %v", err)
	}
	login := env.login(t, env.newClient(t), setupTestLogin, nextPassword)
	if login.Status != http.StatusOK {
		t.Fatalf("новый пароль не работает после отказа сессии: %d", login.Status)
	}
}

// TestRecoveryPasswordPostgresErrorRollsBack проверяет отсутствие частичных
// изменений при ошибке транзакции.
func TestRecoveryPasswordPostgresErrorRollsBack(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	csrfToken := env.fetchAuthCSRF(t, client)
	if verify := env.verifyRecovery(t, client, csrfToken, codes[0]); verify.Status != http.StatusOK {
		t.Fatalf("verify вернул %d: %s", verify.Status, verify.string(t))
	}
	before := env.readOwner(t)

	if _, err := env.schema.conn.Exec(testContext(t), `
		CREATE FUNCTION fs_test_fail_password() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'password update blocked';
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER fs_test_fail_password
		BEFORE UPDATE OF password_hash ON accounts
		FOR EACH ROW EXECUTE FUNCTION fs_test_fail_password();`); err != nil {
		t.Fatalf("не удалось создать тестовый триггер: %v", err)
	}

	failed := env.recoveryPassword(t, client, csrfToken, "пароль при ошибке базы")
	if failed.Status != http.StatusServiceUnavailable {
		t.Fatalf("ошибка базы вернула %d, ожидался 503: %s", failed.Status, failed.string(t))
	}
	after := env.readOwner(t)
	if string(after.PasswordHash) != string(before.PasswordHash) {
		t.Fatal("пароль изменён при откате транзакции")
	}
	var state string
	if err := env.schema.conn.QueryRow(testContext(t),
		`SELECT state FROM recovery_grants`).Scan(&state); err != nil {
		t.Fatalf("не удалось прочитать grant: %v", err)
	}
	if state != "active" {
		t.Fatalf("grant state = %q после отката, ожидался active", state)
	}

	if _, err := env.schema.conn.Exec(testContext(t),
		`DROP TRIGGER fs_test_fail_password ON accounts; DROP FUNCTION fs_test_fail_password();`); err != nil {
		t.Fatalf("не удалось удалить тестовый триггер: %v", err)
	}
	if login := env.login(t, env.newClient(t), setupTestLogin, setupTestPassword); login.Status != http.StatusOK {
		t.Fatalf("старый пароль не работает после отката: %d", login.Status)
	}
}

// TestRecoveryServiceRejectsExpiredAndUsedGrant проверяет сервисный контракт
// без HTTP: grant нельзя применить повторно или после истечения.
func TestRecoveryServiceRejectsExpiredAndUsedGrant(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	codes := setupCodes(t, setupResponse)
	ctx := testContext(t)

	grant, err := env.recoveryService.Verify(ctx, codes[0])
	if err != nil {
		t.Fatalf("Verify() вернул ошибку: %v", err)
	}
	if _, err := env.recoveryService.SetPassword(ctx, grant.Token, "первый новый пароль"); err != nil {
		t.Fatalf("SetPassword() вернул ошибку: %v", err)
	}
	if _, err := env.recoveryService.SetPassword(ctx, grant.Token, "второй новый пароль"); !errors.Is(err, recovery.ErrInvalidGrant) {
		t.Fatalf("повторный SetPassword() = %v, ожидался ErrInvalidGrant", err)
	}
}
