package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/invitation"
	"github.com/andr-235/familyspace/core/internal/session"
)

const (
	// invitationMaxBodyBytes ограничивает тело выпуска и отзыва: полей нет,
	// поэтому запас нужен только для пустого JSON-объекта.
	invitationMaxBodyBytes = 4 << 10
)

// InvitationDeps — зависимости маршрутов приглашений. Проверка Origin, CSRF и
// аутентификация используют общие зависимости Auth, чтобы приглашения не
// дублировали локальный allowlist и CSRF-издатель.
type InvitationDeps struct {
	Service *invitation.Service
	// Sessions выдаёт сессию активированного участника после COMMIT. Отдельное
	// поле позволяет проверить отказ выдачи сессии, не откатывая транзакцию.
	Sessions *session.Service
}

// registerInvitationRoutes добавляет три маршрута приглашений и JSON 405 для
// остальных методов.
func registerInvitationRoutes(mux *http.ServeMux, deps Deps) {
	handlers := invitationHandlers{deps: deps}

	mux.HandleFunc("POST /v1/invitations", handlers.create)
	mux.HandleFunc("GET /v1/invitations/current", handlers.current)
	mux.HandleFunc("DELETE /v1/invitations/current", handlers.revoke)
	mux.HandleFunc("POST /v1/invitations/activate", handlers.activate)

	mux.HandleFunc("/v1/invitations", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/invitations/current", setupMethodNotAllowed(http.MethodGet+", "+http.MethodDelete))
	mux.HandleFunc("/v1/invitations/activate", setupMethodNotAllowed(http.MethodPost))
}

type invitationHandlers struct {
	deps Deps
}

// create выпускает приглашение. Требуется полная сессия текущего владельца,
// разрешённый Origin, JSON и CSRF сессии. Сырой токен возвращается ровно один
// раз в этом ответе с Cache-Control: no-store.
func (h invitationHandlers) create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	if !auth.available(w, r) || !auth.requireOrigin(w, r) || !auth.requireJSON(w, r) {
		return
	}
	principal, ok := auth.authenticate(w, r)
	if !ok {
		return
	}
	if !auth.requireSessionCSRF(w, r, principal) {
		return
	}
	if principal.Scope != session.ScopeFull || !principal.IsOwner {
		writeError(w, http.StatusForbidden, "forbidden", "действие доступно только владельцу пространства")
		return
	}
	if bodyError := decodeOptionalJSONObject(w, r); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}
	if h.deps.Invitation.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	created, err := h.deps.Invitation.Service.Create(r.Context(), invitation.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "приглашение не создано")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"status":     "invitation_created",
		"token":      created.Token,
		"created_at": created.CreatedAt,
		"expires_at": created.ExpiresAt,
	})
}

// current возвращает актуальное состояние приглашения без сырого токена.
// Просроченное, использованное, отозванное или заменённое приглашение не
// выдаётся как действующее; чтение ничего не создаёт и не продлевает.
func (h invitationHandlers) current(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.authenticate(w, r)
	if !ok {
		return
	}
	if principal.Scope != session.ScopeFull || !principal.IsOwner {
		writeError(w, http.StatusForbidden, "forbidden", "действие доступно только владельцу пространства")
		return
	}
	if h.deps.Invitation.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	current, err := h.deps.Invitation.Service.Current(r.Context(), invitation.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "состояние приглашения не получено")
		return
	}
	if current == nil {
		writeJSON(w, http.StatusOK, map[string]any{"invitation": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"invitation": map[string]any{
			"status":     current.Status,
			"created_at": current.CreatedAt,
			"expires_at": current.ExpiresAt,
		},
	})
}

// revoke отзывает действующее приглашение. Повторный запрос безопасен и
// сообщает, что активного приглашения нет. Использованные приглашения и
// созданные членства не затрагиваются.
func (h invitationHandlers) revoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	if !auth.available(w, r) || !auth.requireOrigin(w, r) || !auth.requireJSON(w, r) {
		return
	}
	principal, ok := auth.authenticate(w, r)
	if !ok {
		return
	}
	if !auth.requireSessionCSRF(w, r, principal) {
		return
	}
	if principal.Scope != session.ScopeFull || !principal.IsOwner {
		writeError(w, http.StatusForbidden, "forbidden", "действие доступно только владельцу пространства")
		return
	}
	if bodyError := decodeOptionalJSONObject(w, r); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}
	if h.deps.Invitation.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	revoked, err := h.deps.Invitation.Service.RevokeCurrent(r.Context(), invitation.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "приглашение не отозвано")
		return
	}

	status := "no_active_invitation"
	if revoked {
		status = "invitation_revoked"
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

// activate принимает токен из тела POST и атомарно создаёт аккаунт и
// членство. Маршрут публичный: сессия не нужна, но обязательны Origin,
// доавторизационная CSRF-пара, JSON и допустимый формат токена.
func (h invitationHandlers) activate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	if !auth.available(w, r) || !auth.requireOrigin(w, r) || !auth.requireJSON(w, r) {
		return
	}

	var request activationRequest
	if bodyError := decodeAuthBody(w, r, &request,
		"csrf_token, token, login, display_name, password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}
	if !auth.verifyPreAuthCSRF(w, r, request.CSRFToken) {
		return
	}
	if h.deps.Invitation.Service == nil || h.deps.Invitation.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	activation, err := invitation.Normalize(
		request.Token, request.Login, request.DisplayName, request.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	activated, err := h.deps.Invitation.Service.Activate(r.Context(), activation)
	if err != nil {
		h.writeServiceError(w, err, "активация приглашения не выполнена")
		return
	}

	clearSetupCookie(w, r, csrf.CookieName)

	recoveryCodes := make([]string, 0, len(activated.RecoveryCodes))
	for _, code := range activated.RecoveryCodes {
		recoveryCodes = append(recoveryCodes, code.Display())
	}

	// Транзакция уже зафиксирована. Отказ выдачи сессии не отменяет аккаунт и
	// членство: пользователь входит обычным способом, а коды всё равно
	// возвращаются один раз.
	tokens, err := h.deps.Invitation.Sessions.Issue(r.Context(), activated.AccountID, session.ScopeFull)
	if err != nil {
		h.deps.Logger.Warn("сессия активированного участника не создана", "error", err.Error())
		writeJSON(w, http.StatusCreated, map[string]any{
			"status":                    "activated",
			"session_issued":            false,
			"reauthentication_required": true,
			"recovery_codes":            recoveryCodes,
		})
		return
	}

	principal, err := h.deps.Invitation.Sessions.Authenticate(r.Context(), tokens.Token)
	if err != nil {
		_ = h.deps.Invitation.Sessions.Revoke(r.Context(), tokens.SessionID, session.RevokedLoginFailure)
		h.deps.Logger.Warn("сессия активированного участника не проверена", "error", err.Error())
		writeJSON(w, http.StatusCreated, map[string]any{
			"status":                    "activated",
			"session_issued":            false,
			"reauthentication_required": true,
			"recovery_codes":            recoveryCodes,
		})
		return
	}

	setSessionCookie(w, r, tokens.Token)
	response := activationResponse{
		loginResponse: newLoginResponse(principal, tokens.CSRFToken),
		SessionIssued: true,
		RecoveryCodes: recoveryCodes,
	}
	response.Status = "activated"
	writeJSON(w, http.StatusCreated, response)
}

// activationRequest — принятый контракт POST /v1/invitations/activate.
// Токен передаётся только в теле: path и query не используются.
type activationRequest struct {
	CSRFToken   string `json:"csrf_token"`
	Token       string `json:"token"`
	Login       string `json:"login"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

// activationResponse добавляет к обычному ответу входа признак выдачи сессии
// и одноразовый набор резервных кодов.
type activationResponse struct {
	loginResponse
	SessionIssued bool     `json:"session_issued"`
	RecoveryCodes []string `json:"recovery_codes"`
}

// writeServiceError переводит ошибки сервиса в безопасные HTTP-ответы без
// значений запроса, SQL-текста и внутренних идентификаторов.
func (h invitationHandlers) writeServiceError(w http.ResponseWriter, err error, message string) {
	switch {
	case errors.Is(err, invitation.ErrNotOwner):
		writeError(w, http.StatusForbidden, "forbidden", "действие доступно только владельцу пространства")
	case errors.Is(err, invitation.ErrSpaceNotActive):
		writeError(w, http.StatusConflict, "space_inactive", "пространство неактивно")
	case errors.Is(err, invitation.ErrSpaceFull):
		writeError(w, http.StatusConflict, "space_full", "в пространстве нет свободного места")
	case errors.Is(err, invitation.ErrCompositionLocked):
		writeError(w, http.StatusConflict, "ownership_transfer_pending",
			"изменение состава приостановлено незавершённой передачей владения")
	case errors.Is(err, invitation.ErrInvitationInvalid):
		writeError(w, http.StatusConflict, "invitation_invalid",
			"приглашение недействительно или больше не активно")
	case errors.Is(err, invitation.ErrLoginUnavailable):
		writeError(w, http.StatusConflict, "login_unavailable", "логин уже занят или недоступен")
	default:
		h.logError(message, err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
	}
}

func (h invitationHandlers) logError(message string, err error) {
	if h.deps.Logger == nil {
		return
	}
	h.deps.Logger.Error(message, slog.String("error", err.Error()))
}

// decodeOptionalJSONObject принимает пустое тело или пустой JSON-объект.
// Любое поле отклоняется, чтобы клиент не считал принятыми данные, которых
// сервер не понимает.
func decodeOptionalJSONObject(w http.ResponseWriter, r *http.Request) *bodyError {
	limited := http.MaxBytesReader(w, r.Body, invitationMaxBodyBytes)
	decoder := json.NewDecoder(limited)

	var object map[string]json.RawMessage
	if err := decoder.Decode(&object); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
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
			message: "тело запроса должно быть пустым JSON-объектом",
		}
	}
	if object == nil || len(object) != 0 {
		return &bodyError{
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			message: "тело запроса должно быть пустым JSON-объектом",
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
