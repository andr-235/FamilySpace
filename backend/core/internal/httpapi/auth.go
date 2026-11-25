package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/andr-235/familyspace/core/internal/account"
	"github.com/andr-235/familyspace/core/internal/auth"
	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/ratelimit"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/session"
)

const (
	// authMaxBodyBytes ограничивает тело входа и смены пароля: два пароля по
	// 1024 символа (до 4096 байт каждый) и JSON-обёртка помещаются с запасом.
	authMaxBodyBytes = 16 << 10

	// LoginAttemptLimit и LoginAttemptWindow — принятый лимит входа:
	// 10 неудачных попыток за 15 минут на логин и источник.
	LoginAttemptLimit  = 10
	LoginAttemptWindow = 15 * time.Minute

	// RecoveryAttemptLimit и RecoveryAttemptWindow — лимит проверки
	// резервного кода: 5 попыток за 15 минут на адрес прямого соединения.
	RecoveryAttemptLimit  = 5
	RecoveryAttemptWindow = 15 * time.Minute
)

// AuthDeps — зависимости маршрутов входа, текущего пользователя и пароля.
type AuthDeps struct {
	Service  *auth.Service
	Sessions *session.Service
	Issuer   *csrf.Issuer
	Access   SetupAccess
	Limiter  *ratelimit.Limiter
	// Recovery включает маршруты восстановления раздела 4. nil означает, что
	// они отвечают 503, как и при отсутствии зависимости.
	Recovery        *recovery.Service
	RecoveryLimiter *ratelimit.Limiter
}

// registerAuthRoutes добавляет маршруты раздела 3 и JSON 405 для остальных
// методов. Маршруты восстановления и приглашений здесь намеренно отсутствуют.
func registerAuthRoutes(mux *http.ServeMux, deps Deps) {
	handlers := authHandlers{deps: deps}

	mux.HandleFunc("GET /v1/auth/csrf", handlers.issueCSRF)
	mux.HandleFunc("GET /v1/auth/session/csrf", handlers.sessionCSRF)
	mux.HandleFunc("POST /v1/auth/login", handlers.login)
	mux.HandleFunc("POST /v1/auth/logout", handlers.logout)
	mux.HandleFunc("POST /v1/auth/password", handlers.changePassword)
	mux.HandleFunc("POST /v1/auth/recovery/verify", handlers.recoveryVerify)
	mux.HandleFunc("POST /v1/auth/recovery/password", handlers.recoveryPassword)
	mux.HandleFunc("POST /v1/auth/recovery-codes/reissue", handlers.reissueRecoveryCodes)
	mux.HandleFunc("GET /v1/me", handlers.me)

	mux.HandleFunc("/v1/auth/csrf", setupMethodNotAllowed(http.MethodGet))
	mux.HandleFunc("/v1/auth/session/csrf", setupMethodNotAllowed(http.MethodGet))
	mux.HandleFunc("/v1/auth/login", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/auth/logout", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/auth/password", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/auth/recovery/verify", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/auth/recovery/password", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/auth/recovery-codes/reissue", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/me", setupMethodNotAllowed(http.MethodGet))
}

type authHandlers struct {
	deps Deps
}

// issueCSRF выдаёт доавторизационную пару cookie + токен на 15 минут для
// входа, мастера настройки и будущей активации приглашения.
func (h authHandlers) issueCSRF(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) {
		return
	}
	if h.deps.Auth.Issuer == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	value, token, err := h.deps.Auth.Issuer.Issue()
	if err != nil {
		h.deps.Logger.Error("csrf-пара не выдана", "error", err.Error())
		writeError(w, http.StatusInternalServerError, "internal_error", "csrf-пара не выдана")
		return
	}
	setSetupCookie(w, r, csrf.CookieName, value, int(csrf.TTL/time.Second))
	writeJSON(w, http.StatusOK, map[string]string{"csrf_token": token})
}

// sessionCSRF возвращает производный CSRF действующей сессии. Это GET, но он
// при наличии Origin проверяется по тому же allowlist; отсутствие Origin не
// ломает same-origin переход после перезагрузки. Маршрут не создаёт сессию и
// не продлевает абсолютный срок.
func (h authHandlers) sessionCSRF(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) || !h.allowOptionalOrigin(w, r) {
		return
	}
	if h.deps.Auth == nil || h.deps.Auth.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	principal, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	cookie, err := r.Cookie(session.CookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return
	}

	token, err := h.deps.Auth.Sessions.RecoverCSRF(r.Context(), principal, cookie.Value)
	switch {
	case errors.Is(err, session.ErrInvalid):
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return
	case err != nil:
		h.deps.Logger.Error("csrf сессии не восстановлен", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"csrf_token": token})
}

// login проверяет Origin, JSON, доавторизационную CSRF-пару, лимит и учётные
// данные. При успехе создаётся новая серверная сессия и cookie fs_session.
func (h authHandlers) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) || !h.requireOrigin(w, r) || !h.requireJSON(w, r) {
		return
	}

	var request loginRequest
	if bodyError := decodeAuthBody(w, r, &request, "csrf_token, login, password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	cookie, err := r.Cookie(csrf.CookieName)
	if err != nil || cookie.Value == "" ||
		h.deps.Auth.Issuer == nil ||
		h.deps.Auth.Issuer.Verify(cookie.Value, request.CSRFToken) != nil {
		writeError(w, http.StatusForbidden, "csrf_invalid", "csrf-токен отсутствует или недействителен")
		return
	}

	key := loginRateKey(request.Login, clientKey(r))
	retryAfter, allowed := h.deps.Auth.Limiter.Begin(key)
	if !allowed {
		writeRateLimited(w, retryAfter)
		return
	}
	outcome := "cancel"
	defer func() {
		switch outcome {
		case "failure":
			h.deps.Auth.Limiter.Fail(key)
		case "success":
			h.deps.Auth.Limiter.Succeed(key)
		default:
			h.deps.Auth.Limiter.Cancel(key)
		}
	}()

	result, err := h.deps.Auth.Service.Login(r.Context(), request.Login, request.Password)
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		outcome = "failure"
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "неверный логин или пароль")
		return
	case err != nil:
		h.deps.Logger.Error("вход не выполнен", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	principal, err := h.deps.Auth.Sessions.Authenticate(r.Context(), result.Tokens.Token)
	if err != nil {
		// Сессия уже создана, но использовать её нельзя: отзываем, чтобы не
		// оставлять строку без выданного клиенту доступа.
		_ = h.deps.Auth.Sessions.Revoke(r.Context(), result.Tokens.SessionID, session.RevokedLoginFailure)
		h.deps.Logger.Error("сессия входа не проверена", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	outcome = "success"
	setSessionCookie(w, r, result.Tokens.Token)
	clearSetupCookie(w, r, csrf.CookieName)
	writeJSON(w, http.StatusOK, newLoginResponse(principal, result.Tokens.CSRFToken))
}

// me возвращает только данные текущего аккаунта и действительные полномочия.
// Токены, хеши, резервные коды и чужие данные сюда не входят.
func (h authHandlers) me(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) {
		return
	}
	principal, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, newMeResponse(principal))
}

// logout отзывает текущую сессию и очищает cookie. Старый токен после этого
// не принимается, в том числе после перезапуска Core API.
func (h authHandlers) logout(w http.ResponseWriter, r *http.Request) {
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

	if err := h.deps.Auth.Sessions.Revoke(r.Context(), principal.SessionID, session.RevokedLogout); err != nil {
		h.deps.Logger.Error("сессия не отозвана", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

// changePassword требует действующую сессию, CSRF-токен и текущий пароль.
// Новый хеш и отзыв всех сессий фиксируются одной транзакцией.
func (h authHandlers) changePassword(w http.ResponseWriter, r *http.Request) {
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
	// export_only разрешает только уведомление, экспорт и выход. Смена
	// пароля меняет учётные данные и отзывает сессии, поэтому в этом режиме
	// она запрещена.
	if principal.Scope != session.ScopeFull {
		writeError(w, http.StatusForbidden, "forbidden", "смена пароля недоступна в режиме экспорта")
		return
	}

	var request passwordChangeRequest
	if bodyError := decodeAuthBody(w, r, &request, "current_password, new_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	err := h.deps.Auth.Service.ChangePassword(r.Context(),
		principal.SessionID, principal.AccountID, request.CurrentPassword, request.NewPassword)
	switch {
	case errors.Is(err, password.ErrLength):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "неверный текущий пароль")
		return
	case errors.Is(err, auth.ErrInvalidSession):
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return
	case err != nil:
		h.deps.Logger.Error("пароль не изменён", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                    "password_changed",
		"reauthentication_required": true,
	})
}

// available проверяет Host по тому же локальному allowlist, что и мастер
// настройки. Недопустимый Host не отличается от неизвестного маршрута.
func (h authHandlers) available(w http.ResponseWriter, r *http.Request) bool {
	if !h.deps.Auth.Access.AllowsHost(r.Host) {
		setupNotFound(w)
		return false
	}
	return true
}

// requireOrigin требует ровно один Origin из локального allowlist.
func (h authHandlers) requireOrigin(w http.ResponseWriter, r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 || !h.deps.Auth.Access.AllowsOrigin(origins[0]) {
		writeError(w, http.StatusForbidden, "origin_not_allowed",
			"изменяющий запрос должен приходить с разрешённого локального origin")
		return false
	}
	return true
}

// allowOptionalOrigin требует ровно один разрешённый Origin, если он передан.
// GET после перезагрузки может не содержать Origin; ослабления для изменяющих
// запросов это не создаёт, потому что они используют requireOrigin.
func (h authHandlers) allowOptionalOrigin(w http.ResponseWriter, r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 || !h.deps.Auth.Access.AllowsOrigin(origins[0]) {
		writeError(w, http.StatusForbidden, "origin_not_allowed",
			"запрос должен приходить с разрешённого локального origin")
		return false
	}
	return true
}

func (h authHandlers) requireJSON(w http.ResponseWriter, r *http.Request) bool {
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
			"требуется Content-Type application/json")
		return false
	}
	return true
}

// authenticate читает cookie сессии и проверяет её в PostgreSQL. Ошибка базы
// не превращается в 401: клиент получает 503, а не повод удалять cookie.
func (h authHandlers) authenticate(w http.ResponseWriter, r *http.Request) (session.Principal, bool) {
	if h.deps.Auth.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return session.Principal{}, false
	}
	cookie, err := r.Cookie(session.CookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return session.Principal{}, false
	}

	principal, err := h.deps.Auth.Sessions.Authenticate(r.Context(), cookie.Value)
	switch {
	case errors.Is(err, session.ErrInvalid):
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return session.Principal{}, false
	case err != nil:
		h.deps.Logger.Error("сессия не проверена", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return session.Principal{}, false
	}
	return principal, true
}

func (h authHandlers) requireSessionCSRF(w http.ResponseWriter, r *http.Request, principal session.Principal) bool {
	values := r.Header.Values(session.CSRFHeader)
	if len(values) != 1 || values[0] == "" || !session.VerifyCSRF(principal, values[0]) {
		writeError(w, http.StatusForbidden, "csrf_invalid", "csrf-токен отсутствует или недействителен")
		return false
	}
	return true
}

// loginRequest — принятый контракт POST /v1/auth/login.
type loginRequest struct {
	CSRFToken string `json:"csrf_token"`
	Login     string `json:"login"`
	Password  string `json:"password"`
}

type passwordChangeRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func decodeAuthBody(w http.ResponseWriter, r *http.Request, destination any, fields string) *bodyError {
	limited := http.MaxBytesReader(w, r.Body, authMaxBodyBytes)
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(destination); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return &bodyError{
				status:  http.StatusRequestEntityTooLarge,
				code:    "request_too_large",
				message: "тело запроса слишком велико",
			}
		}
		return &bodyError{
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			message: "тело запроса должно быть JSON-объектом с полями " + fields,
		}
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return &bodyError{
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			message: "в теле запроса должен быть ровно один JSON-объект",
		}
	}
	return nil
}

// loginRateKey не зависит от регистра и пробелов логина. Для недопустимого
// формата ключ ограничен хешем, чтобы тело запроса не раздувало карту.
func loginRateKey(loginValue, client string) string {
	normalized, valid := account.NormalizeLogin(loginValue)
	if !valid {
		sum := sha256.Sum256([]byte(normalized))
		normalized = "invalid:" + hex.EncodeToString(sum[:8])
	}
	return normalized + "|" + client
}

func writeRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retryAfter)))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "слишком много попыток входа")
}

func retryAfterSeconds(retryAfter time.Duration) int {
	seconds := int64((retryAfter + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return int(seconds)
}

type accountPayload struct {
	ID          string     `json:"id"`
	Login       string     `json:"login"`
	DisplayName string     `json:"display_name"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"created_at"`
	PurgeDueAt  *time.Time `json:"purge_due_at,omitempty"`
}

type accessPayload struct {
	State      string `json:"state"`
	SpaceState string `json:"space_state,omitempty"`
}

type membershipPayload struct {
	ID          string    `json:"id"`
	Role        string    `json:"role"`
	Slot        int       `json:"slot"`
	State       string    `json:"state"`
	AuthorAlias string    `json:"author_alias"`
	JoinedAt    time.Time `json:"joined_at"`
}

type spacePayload struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

type loginResponse struct {
	// Status заполняется только завершением восстановления; обычный вход его
	// не возвращает.
	Status     string             `json:"status,omitempty"`
	CSRFToken  string             `json:"csrf_token"`
	Account    accountPayload     `json:"account"`
	Scope      string             `json:"scope"`
	Access     accessPayload      `json:"access"`
	Membership *membershipPayload `json:"membership"`
	Space      *spacePayload      `json:"space"`
}

type meResponse struct {
	Account    accountPayload     `json:"account"`
	Scope      string             `json:"scope"`
	Access     accessPayload      `json:"access"`
	Membership *membershipPayload `json:"membership"`
	Space      *spacePayload      `json:"space"`
}

func newLoginResponse(principal session.Principal, csrfToken string) loginResponse {
	accountValue, scope, access, membership, space := principalPayload(principal)
	return loginResponse{
		CSRFToken:  csrfToken,
		Account:    accountValue,
		Scope:      scope,
		Access:     access,
		Membership: membership,
		Space:      space,
	}
}

func newMeResponse(principal session.Principal) meResponse {
	accountValue, scope, access, membership, space := principalPayload(principal)
	return meResponse{
		Account:    accountValue,
		Scope:      scope,
		Access:     access,
		Membership: membership,
		Space:      space,
	}
}

// principalPayload отбрасывает членство и пространство, когда действительный
// scope не полный: export_only не должен выглядеть как доступ к пространству.
func principalPayload(principal session.Principal) (
	accountPayload, string, accessPayload, *membershipPayload, *spacePayload,
) {
	accountValue := accountPayload{
		ID:          principal.AccountID,
		Login:       principal.Login,
		DisplayName: principal.DisplayName,
		State:       principal.AccountState,
		CreatedAt:   principal.AccountCreatedAt,
		PurgeDueAt:  principal.PurgeDueAt,
	}
	access := accessPayload{State: principal.AccountState}
	if principal.Scope != session.ScopeFull || principal.MembershipID == "" {
		return accountValue, principal.Scope, access, nil, nil
	}

	role := "member"
	if principal.IsOwner {
		role = "owner"
	}
	membership := &membershipPayload{
		ID:          principal.MembershipID,
		Role:        role,
		Slot:        principal.Slot,
		State:       "active",
		AuthorAlias: principal.AuthorAlias,
		JoinedAt:    principal.MembershipJoinedAt,
	}
	space := &spacePayload{ID: principal.SpaceID, State: principal.SpaceState}
	access.SpaceState = principal.SpaceState
	return accountValue, principal.Scope, access, membership, space
}
