package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/andr-235/familyspace/core/internal/ownership"
	"github.com/andr-235/familyspace/core/internal/session"
)

// OwnershipDeps — зависимости маршрутов передачи владения.
type OwnershipDeps struct {
	Service *ownership.Service
}

// registerOwnershipRoutes добавляет инициацию, подтверждение и отмену
// передачи. Остальные методы получают JSON 405.
func registerOwnershipRoutes(mux *http.ServeMux, deps Deps) {
	handlers := ownershipHandlers{deps: deps}

	mux.HandleFunc("GET /v1/ownership-transfer", handlers.current)
	mux.HandleFunc("POST /v1/ownership-transfer", handlers.initiate)
	mux.HandleFunc("POST /v1/ownership-transfer/confirm", handlers.confirm)
	mux.HandleFunc("DELETE /v1/ownership-transfer", handlers.cancel)

	mux.HandleFunc("/v1/ownership-transfer",
		setupMethodNotAllowed(http.MethodGet+", "+http.MethodPost+", "+http.MethodDelete))
	mux.HandleFunc("/v1/ownership-transfer/confirm", setupMethodNotAllowed(http.MethodPost))
}

type ownershipHandlers struct {
	deps Deps
}

// current возвращает состояние действующей передачи обеим сторонам без
// идентификаторов. export_only получает 403; просроченная передача — null.
func (h ownershipHandlers) current(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Ownership == nil || h.deps.Ownership.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.authenticate(w, r)
	if !ok {
		return
	}
	if principal.Scope != session.ScopeFull {
		writeError(w, http.StatusForbidden, "forbidden", "передача доступна только действующим участникам")
		return
	}

	current, err := h.deps.Ownership.Service.Current(r.Context(), ownership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "состояние передачи не получено")
		return
	}
	if current == nil {
		writeJSON(w, http.StatusOK, map[string]any{"transfer": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"transfer": map[string]any{
			"status":       current.Status,
			"requested_at": current.RequestedAt,
			"expires_at":   current.ExpiresAt,
		},
	})
}

// initiate создаёт pending-передачу. Текущий владелец подтверждает пароль;
// целевой участник определяется сервером по активным членствам.
func (h ownershipHandlers) initiate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Ownership == nil || h.deps.Ownership.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireFullMutation(w, r)
	if !ok {
		return
	}

	var request ownershipPasswordRequest
	if bodyError := decodeAuthBody(w, r, &request, "current_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	transfer, err := h.deps.Ownership.Service.Initiate(r.Context(), ownership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	}, request.CurrentPassword)
	if err != nil {
		h.writeServiceError(w, err, "передача владения не инициирована")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ownership_transfer_pending",
		"initiated_at": transfer.InitiatedAt,
		"expires_at":   transfer.ExpiresAt,
	})
}

// confirm подтверждает передачу целевым участником и отзывает сессии обоих.
// Новая сессия не выдаётся: пользователи входят заново.
func (h ownershipHandlers) confirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Ownership == nil || h.deps.Ownership.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireFullMutation(w, r)
	if !ok {
		return
	}

	var request ownershipPasswordRequest
	if bodyError := decodeAuthBody(w, r, &request, "current_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	if _, err := h.deps.Ownership.Service.Confirm(r.Context(), ownership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	}, request.CurrentPassword); err != nil {
		h.writeServiceError(w, err, "передача владения не подтверждена")
		return
	}

	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                    "ownership_transfer_confirmed",
		"reauthentication_required": true,
	})
}

// cancel отменяет передачу владельцем или отклоняет её целевым участником.
// Роли и указатель владельца не меняются.
func (h ownershipHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Ownership == nil || h.deps.Ownership.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireFullMutation(w, r)
	if !ok {
		return
	}
	if bodyError := decodeOptionalJSONObject(w, r); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	outcome, err := h.deps.Ownership.Service.Cancel(r.Context(), ownership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "передача владения не отменена")
		return
	}

	status := "no_pending_ownership_transfer"
	switch outcome {
	case ownership.CancelCancelled:
		status = "ownership_transfer_cancelled"
	case ownership.CancelExpired:
		status = "ownership_transfer_expired"
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

type ownershipPasswordRequest struct {
	CurrentPassword string `json:"current_password"`
}

// writeServiceError переводит ошибки передачи в безопасные HTTP-ответы без
// значений запроса, SQL-текста и внутренних идентификаторов.
func (h ownershipHandlers) writeServiceError(w http.ResponseWriter, err error, message string) {
	switch {
	case errors.Is(err, ownership.ErrNotOwner):
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только текущему владельцу")
	case errors.Is(err, ownership.ErrNotTarget):
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только целевому участнику")
	case errors.Is(err, ownership.ErrNotParticipant):
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только стороне передачи")
	case errors.Is(err, ownership.ErrInvalidPassword):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "неверный пароль")
	case errors.Is(err, ownership.ErrSpaceNotActive):
		writeError(w, http.StatusConflict, "space_inactive", "пространство неактивно")
	case errors.Is(err, ownership.ErrTransferPending):
		writeError(w, http.StatusConflict, "ownership_transfer_pending",
			"передача владения уже инициирована")
	case errors.Is(err, ownership.ErrTransferNotPending):
		writeError(w, http.StatusConflict, "ownership_transfer_not_pending",
			"незавершённая передача отсутствует")
	case errors.Is(err, ownership.ErrTransferExpired):
		writeError(w, http.StatusConflict, "ownership_transfer_expired",
			"срок передачи владения истёк")
	case errors.Is(err, ownership.ErrTransferConflict):
		writeError(w, http.StatusConflict, "ownership_transfer_conflict",
			"состояние передачи изменилось")
	case errors.Is(err, ownership.ErrNoTarget):
		writeError(w, http.StatusConflict, "ownership_transfer_unavailable",
			"в пространстве нет второго активного участника")
	default:
		h.logError(message, err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
	}
}

func (h ownershipHandlers) logError(message string, err error) {
	if h.deps.Logger == nil {
		return
	}
	h.deps.Logger.Error(message, slog.String("error", err.Error()))
}
