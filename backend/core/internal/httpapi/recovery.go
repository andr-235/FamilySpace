package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/session"
)

const (
	// RecoveryCookieName — отдельная HttpOnly cookie процедуры восстановления.
	// Она не является сессией и не принимается маршрутами /v1/me или /v1/export.
	RecoveryCookieName = "fs_recovery"
	// RecoveryCookiePath совпадает с Path остальных cookie: браузер видит
	// внешние пути с префиксом /api, который удаляет gateway, поэтому Path
	// /v1/auth/recovery не отправлялся бы на /api/v1/auth/recovery/password.
	// Ценность grant ограничена не Path, а тем, что его принимает только
	// установка нового пароля и только вместе с CSRF-парой.
	RecoveryCookiePath = "/"
)

// recoveryVerifyRequest — принятый контракт POST /v1/auth/recovery/verify.
type recoveryVerifyRequest struct {
	CSRFToken string `json:"csrf_token"`
	Code      string `json:"code"`
}

// recoveryPasswordRequest — принятый контракт POST /v1/auth/recovery/password.
type recoveryPasswordRequest struct {
	CSRFToken   string `json:"csrf_token"`
	NewPassword string `json:"new_password"`
}

type reissueRequest struct {
	CurrentPassword string `json:"current_password"`
}

// recoveryVerify проверяет резервный код, погашает его, отзывает все сессии и
// выдаёт grant на 15 минут. Grant передаётся только отдельной HttpOnly cookie
// и не является полноценной сессией; Path задан в RecoveryCookiePath.
func (h authHandlers) recoveryVerify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) || !h.requireOrigin(w, r) || !h.requireJSON(w, r) {
		return
	}

	var request recoveryVerifyRequest
	if bodyError := decodeAuthBody(w, r, &request, "csrf_token, code"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}
	if !h.verifyPreAuthCSRF(w, r, request.CSRFToken) {
		return
	}
	if h.deps.Auth.Recovery == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	key := recoveryRateKey(clientKey(r))
	retryAfter, allowed := h.deps.Auth.RecoveryLimiter.Begin(key)
	if !allowed {
		writeRateLimitedRecovery(w, retryAfter)
		return
	}
	outcome := "cancel"
	defer func() {
		switch outcome {
		case "failure":
			h.deps.Auth.RecoveryLimiter.Fail(key)
		case "success":
			h.deps.Auth.RecoveryLimiter.Succeed(key)
		default:
			h.deps.Auth.RecoveryLimiter.Cancel(key)
		}
	}()

	grant, err := h.deps.Auth.Recovery.Verify(r.Context(), request.Code)
	switch {
	case errors.Is(err, recovery.ErrInvalidCode):
		outcome = "failure"
		writeError(w, http.StatusUnauthorized, "invalid_recovery_code", "резервный код недействителен")
		return
	case err != nil:
		h.deps.Logger.Error("проверка резервного кода не выполнена", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	outcome = "success"
	setRecoveryCookie(w, r, grant.Token)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "recovery_started",
		"expires_at": grant.ExpiresAt.UTC(),
	})
}

// recoveryPassword завершает восстановление: проверяет grant, устанавливает
// новый Argon2id-хеш и только после этого выдаёт новую сессию с пересчитанным
// на сервере scope. Ошибка выдачи сессии не отменяет смену пароля.
func (h authHandlers) recoveryPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) || !h.requireOrigin(w, r) || !h.requireJSON(w, r) {
		return
	}

	var request recoveryPasswordRequest
	if bodyError := decodeAuthBody(w, r, &request, "csrf_token, new_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}
	if !h.verifyPreAuthCSRF(w, r, request.CSRFToken) {
		return
	}
	if h.deps.Auth.Recovery == nil || h.deps.Auth.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	cookie, err := r.Cookie(RecoveryCookieName)
	if err != nil || cookie.Value == "" {
		clearRecoveryCookie(w, r)
		writeError(w, http.StatusUnauthorized, "recovery_invalid", "процедура восстановления недействительна")
		return
	}

	result, err := h.deps.Auth.Recovery.SetPassword(r.Context(), cookie.Value, request.NewPassword)
	switch {
	case errors.Is(err, password.ErrLength):
		// Grant остаётся действующим: пользователь может повторить ввод
		// пароля до истечения 15 минут.
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	case errors.Is(err, recovery.ErrInvalidGrant):
		clearRecoveryCookie(w, r)
		writeError(w, http.StatusUnauthorized, "recovery_invalid", "процедура восстановления недействительна")
		return
	case err != nil:
		h.deps.Logger.Error("пароль восстановления не изменён", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	clearRecoveryCookie(w, r)
	clearSetupCookie(w, r, csrf.CookieName)

	tokens, err := h.deps.Auth.Sessions.Issue(r.Context(), result.AccountID, result.Scope)
	if err != nil {
		// Пароль уже изменён: повторная попытка не должна его отменять.
		// Пользователь входит обычным способом с новым паролем.
		h.deps.Logger.Warn("сессия после восстановления не создана", "error", err.Error())
		writeJSON(w, http.StatusOK, map[string]any{
			"status":                    "password_changed",
			"reauthentication_required": true,
		})
		return
	}

	principal, err := h.deps.Auth.Sessions.Authenticate(r.Context(), tokens.Token)
	if err != nil {
		_ = h.deps.Auth.Sessions.Revoke(r.Context(), tokens.SessionID, session.RevokedLoginFailure)
		h.deps.Logger.Warn("сессия после восстановления не проверена", "error", err.Error())
		writeJSON(w, http.StatusOK, map[string]any{
			"status":                    "password_changed",
			"reauthentication_required": true,
		})
		return
	}

	setSessionCookie(w, r, tokens.Token)
	response := newLoginResponse(principal, tokens.CSRFToken)
	response.Status = "password_changed"
	writeJSON(w, http.StatusOK, response)
}

// reissueRecoveryCodes перевыпускает набор после подтверждения текущего
// пароля. Требуется полная сессия, Origin, JSON и CSRF сессии.
func (h authHandlers) reissueRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) || !h.requireOrigin(w, r) || !h.requireJSON(w, r) {
		return
	}
	principal, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	if !h.requireSessionCSRF(w, r, principal) {
		return
	}
	// Перевыпуск меняет учётные данные и запрещён в export_only.
	if principal.Scope != session.ScopeFull {
		writeError(w, http.StatusForbidden, "forbidden", "перевыпуск недоступен в режиме экспорта")
		return
	}
	if h.deps.Auth.Recovery == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	var request reissueRequest
	if bodyError := decodeAuthBody(w, r, &request, "current_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	codes, err := h.deps.Auth.Recovery.Reissue(r.Context(), principal.AccountID, request.CurrentPassword)
	switch {
	case errors.Is(err, recovery.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "неверный текущий пароль")
		return
	case err != nil:
		h.deps.Logger.Error("резервные коды не перевыпущены", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	displayCodes := make([]string, 0, len(codes))
	for _, code := range codes {
		displayCodes = append(displayCodes, code.Display())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "recovery_codes_reissued",
		"recovery_codes": displayCodes,
	})
}

// verifyPreAuthCSRF проверяет доавторизационную пару cookie + токен. Пара не
// привязана к сессии и живёт 15 минут; grant не даёт полномочий без неё.
func (h authHandlers) verifyPreAuthCSRF(w http.ResponseWriter, r *http.Request, token string) bool {
	cookie, err := r.Cookie(csrf.CookieName)
	if err != nil || cookie.Value == "" || h.deps.Auth.Issuer == nil ||
		h.deps.Auth.Issuer.Verify(cookie.Value, token) != nil {
		writeError(w, http.StatusForbidden, "csrf_invalid", "csrf-токен отсутствует или недействителен")
		return false
	}
	return true
}

func setRecoveryCookie(w http.ResponseWriter, r *http.Request, token string) {
	setCookieWithPath(w, r, RecoveryCookieName, token, RecoveryCookiePath, int(recovery.GrantTTL/time.Second))
}

func clearRecoveryCookie(w http.ResponseWriter, r *http.Request) {
	setCookieWithPath(w, r, RecoveryCookieName, "", RecoveryCookiePath, -1)
}

func recoveryRateKey(client string) string {
	return "recovery|" + client
}

func writeRateLimitedRecovery(w http.ResponseWriter, retryAfter time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retryAfter)))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "слишком много попыток восстановления")
}
