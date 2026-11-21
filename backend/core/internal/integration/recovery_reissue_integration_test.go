//go:build integration

package integration

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/andr-235/familyspace/core/internal/recovery"
)

// TestReissueRecoveryCodesInvalidatesPreviousSet проверяет подтверждение
// пароля, полную замену набора и одноразовый показ новых кодов.
func TestReissueRecoveryCodesInvalidatesPreviousSet(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	oldCodes := setupCodes(t, setupResponse)

	client := env.newClient(t)
	_, csrfToken := env.loginOK(t, client)

	reissued := env.reissueCodes(t, client, csrfToken, setupTestPassword)
	if reissued.Status != http.StatusOK {
		t.Fatalf("reissue вернул %d: %s", reissued.Status, reissued.string(t))
	}
	if cache := reissued.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q", cache)
	}
	newCodes := setupCodes(t, reissued)
	if len(newCodes) != recovery.CodeCount {
		t.Fatalf("новых кодов %d, ожидалось %d", len(newCodes), recovery.CodeCount)
	}
	assertNoSensitiveValues(t, "ответ перевыпуска", reissued.string(t),
		setupTestPassword, oldCodes[0])
	if bodyContains(reissued, oldCodes[0]) {
		t.Fatal("ответ перевыпуска содержит прежний код")
	}

	oldSet := make(map[string]struct{}, len(oldCodes))
	for _, code := range oldCodes {
		oldSet[code] = struct{}{}
	}
	for _, code := range newCodes {
		if _, exists := oldSet[code]; exists {
			t.Fatalf("новый набор повторяет прежний код")
		}
	}

	if count := env.count(t, "recovery_codes"); count != recovery.CodeCount {
		t.Fatalf("в базе %d кодов, ожидалось %d", count, recovery.CodeCount)
	}
	for _, code := range oldCodes {
		if countRows(t, testContext(t), env.schema.conn,
			`SELECT count(*) FROM recovery_codes WHERE code_hash = $1`, mustHash(t, code)) != 0 {
			t.Fatal("прежний код остался в базе после перевыпуска")
		}
	}
	for _, code := range newCodes {
		if countRows(t, testContext(t), env.schema.conn,
			`SELECT count(*) FROM recovery_codes WHERE code_hash = $1`, mustHash(t, code)) != 1 {
			t.Fatal("новый код отсутствует в базе")
		}
	}

	// Неверный пароль не меняет набор.
	wrong := env.reissueCodes(t, client, csrfToken, "неверный текущий пароль")
	if wrong.Status != http.StatusUnauthorized {
		t.Fatalf("неверный пароль вернул %d, ожидался 401: %s", wrong.Status, wrong.string(t))
	}
	for _, code := range newCodes {
		if countRows(t, testContext(t), env.schema.conn,
			`SELECT count(*) FROM recovery_codes WHERE code_hash = $1`, mustHash(t, code)) != 1 {
			t.Fatal("неверный пароль изменил набор кодов")
		}
	}

	// Прежний код недействителен, новый работает.
	verifyClient := env.newClient(t)
	verifyCSRF := env.fetchAuthCSRF(t, verifyClient)
	if response := env.verifyRecovery(t, verifyClient, verifyCSRF, oldCodes[0]); response.Status != http.StatusUnauthorized {
		t.Fatalf("прежний код вернул %d, ожидался 401: %s", response.Status, response.string(t))
	}
	if response := env.verifyRecovery(t, verifyClient, verifyCSRF, newCodes[0]); response.Status != http.StatusOK {
		t.Fatalf("новый код вернул %d: %s", response.Status, response.string(t))
	}
}

// TestReissueRecoveryCodesConcurrent проверяет два одновременных перевыпуска:
// после обоих действует только один набор, а прежний код не остаётся.
func TestReissueRecoveryCodesConcurrent(t *testing.T) {
	env := newSetupEnvironment(t)
	setupResponse := env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	setupCodesList := setupCodes(t, setupResponse)
	ctx := testContext(t)
	accountID := env.accountIDByLogin(t, setupTestLogin)

	var (
		waitGroup sync.WaitGroup
		mutex     sync.Mutex
		sets      [][]recovery.Code
		errs      []error
	)
	for index := 0; index < 2; index++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			codes, err := env.recoveryService.Reissue(ctx, accountID, setupTestPassword)
			mutex.Lock()
			defer mutex.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			sets = append(sets, codes)
		}()
	}
	waitGroup.Wait()
	for _, err := range errs {
		t.Fatalf("конкурентный Reissue() вернул ошибку: %v", err)
	}
	if len(sets) != 2 {
		t.Fatalf("успешных перевыпусков %d, ожидалось 2", len(sets))
	}

	var current [][]byte
	rows, err := env.schema.conn.Query(ctx, `SELECT code_hash FROM recovery_codes`)
	if err != nil {
		t.Fatalf("не удалось прочитать коды: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var hash []byte
		if err := rows.Scan(&hash); err != nil {
			t.Fatalf("не удалось прочитать хеш кода: %v", err)
		}
		current = append(current, hash)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения кодов: %v", err)
	}
	if len(current) != recovery.CodeCount {
		t.Fatalf("в базе %d кодов, ожидалось %d", len(current), recovery.CodeCount)
	}

	matches := 0
	var activeSet []recovery.Code
	for _, set := range sets {
		matched := 0
		for _, code := range set {
			hash := code.Hash()
			for _, stored := range current {
				if string(stored) == string(hash) {
					matched++
					break
				}
			}
		}
		if matched == recovery.CodeCount {
			matches++
			activeSet = set
		}
	}
	if matches != 1 {
		t.Fatalf("наборов, полностью совпавших с базой: %d, ожидался 1", matches)
	}

	// Прежний набор полностью исчез.
	for _, code := range setupCodesList {
		if countRows(t, ctx, env.schema.conn,
			`SELECT count(*) FROM recovery_codes WHERE code_hash = $1`, mustHash(t, code)) != 0 {
			t.Fatal("прежний код остался в базе после перевыпуска")
		}
	}

	// Параллельная проверка действующего кода и перевыпуск: после успешного
	// перевыпуска этот код больше не действует.
	parallelCode := activeSet[0]
	var verifyErr error
	waitGroup.Add(2)
	go func() {
		defer waitGroup.Done()
		_, verifyErr = env.recoveryService.Verify(ctx, parallelCode.Display())
	}()
	go func() {
		defer waitGroup.Done()
		_, _ = env.recoveryService.Reissue(ctx, accountID, setupTestPassword)
	}()
	waitGroup.Wait()
	if verifyErr != nil && !errors.Is(verifyErr, recovery.ErrInvalidCode) {
		t.Fatalf("Verify() вернул неожиданную ошибку: %v", verifyErr)
	}
	if countRows(t, ctx, env.schema.conn,
		`SELECT count(*) FROM recovery_codes WHERE code_hash = $1`, parallelCode.Hash()) != 0 {
		t.Fatal("старый код остался в базе после перевыпуска")
	}
	if _, err := env.recoveryService.Verify(ctx, parallelCode.Display()); !errors.Is(err, recovery.ErrInvalidCode) {
		t.Fatalf("повторная проверка старого кода = %v, ожидался ErrInvalidCode", err)
	}
}

// TestReissueRecoveryCodesForbiddenForExportOnly проверяет запрет перевыпуска
// в режиме export_only.
func TestReissueRecoveryCodesForbiddenForExportOnly(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)
	env.setAccountPendingDeletion(t, setupTestLogin)

	client := env.newClient(t)
	response := env.login(t, client, setupTestLogin, setupTestPassword)
	if response.Status != http.StatusOK {
		t.Fatalf("вход export_only вернул %d", response.Status)
	}
	csrfToken, _ := response.json(t)["csrf_token"].(string)
	if csrfToken == "" {
		t.Fatal("ответ export_only не содержит CSRF")
	}
	reissued := env.reissueCodes(t, client, csrfToken, setupTestPassword)
	if reissued.Status != http.StatusForbidden {
		t.Fatalf("перевыпуск export_only вернул %d, ожидался 403: %s",
			reissued.Status, reissued.string(t))
	}
	if count := env.count(t, "recovery_codes"); count != recovery.CodeCount {
		t.Fatalf("запрещённый перевыпуск изменил коды: %d", count)
	}
}

// TestReissueRecoveryCodesRequiresSessionAndCSRF проверяет защиту маршрута.
func TestReissueRecoveryCodesRequiresSessionAndCSRF(t *testing.T) {
	env := newSetupEnvironment(t)
	env.performSetup(t, setupTestLogin, setupTestName, setupTestPassword)

	anonymous := env.newClient(t)
	if response := env.reissueCodes(t, anonymous, "", setupTestPassword); response.Status != http.StatusUnauthorized {
		t.Fatalf("без сессии вернул %d, ожидался 401: %s", response.Status, response.string(t))
	}

	client := env.newClient(t)
	_, csrfToken := env.loginOK(t, client)
	if response := env.reissueCodes(t, client, "", setupTestPassword); response.Status != http.StatusForbidden {
		t.Fatalf("без CSRF вернул %d, ожидался 403", response.Status)
	}

	withoutOrigin, err := http.NewRequest(http.MethodPost,
		env.server.URL+"/v1/auth/recovery-codes/reissue",
		strings.NewReader(`{"current_password":"`+setupTestPassword+`"}`))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	withoutOrigin.Host = setupTestHost
	withoutOrigin.Header.Set("Content-Type", "application/json")
	withoutOrigin.Header.Set("X-CSRF-Token", csrfToken)
	if response := env.do(t, client, withoutOrigin); response.Status != http.StatusForbidden {
		t.Fatalf("без Origin вернул %d, ожидался 403", response.Status)
	}

	wrongType, err := http.NewRequest(http.MethodPost,
		env.server.URL+"/v1/auth/recovery-codes/reissue",
		strings.NewReader(`{"current_password":"`+setupTestPassword+`"}`))
	if err != nil {
		t.Fatalf("запрос не создан: %v", err)
	}
	wrongType.Host = setupTestHost
	wrongType.Header.Set("Origin", setupTestOrigin)
	wrongType.Header.Set("Content-Type", "text/plain")
	wrongType.Header.Set("X-CSRF-Token", csrfToken)
	if response := env.do(t, client, wrongType); response.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain вернул %d, ожидался 415", response.Status)
	}
}
