package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/andr-235/familyspace/core/internal/membership"
	"github.com/andr-235/familyspace/core/internal/session"
)

// MembershipDeps — зависимости маршрутов выхода и исключения.
type MembershipDeps struct {
	Service *membership.Service
}

// registerMembershipRoutes добавляет выход участника и исключение владельцем.
func registerMembershipRoutes(mux *http.ServeMux, deps Deps) {
	handlers := membershipHandlers{deps: deps}

	mux.HandleFunc("GET /v1/members", handlers.list)
	mux.HandleFunc("POST /v1/membership/leave", handlers.leave)
	mux.HandleFunc("DELETE /v1/members/{id}", handlers.remove)

	mux.HandleFunc("/v1/members", setupMethodNotAllowed(http.MethodGet))
	mux.HandleFunc("/v1/membership/leave", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/members/{id}", setupMethodNotAllowed(http.MethodDelete))
}

type membershipHandlers struct {
	deps Deps
}

// list возвращает действующий состав пространства без чужих логинов. Чтение
// доступно владельцу и участнику; export_only получает 403.
func (h membershipHandlers) list(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Membership == nil || h.deps.Membership.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.authenticate(w, r)
	if !ok {
		return
	}
	if principal.Scope != session.ScopeFull {
		writeError(w, http.StatusForbidden, "forbidden", "состав доступен только действующим участникам")
		return
	}

	members, err := h.deps.Membership.Service.List(r.Context(), membership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "состав пространства не получен")
		return
	}

	payload := make([]memberPayload, 0, len(members))
	for _, member := range members {
		payload = append(payload, memberPayload{
			ID:          member.MembershipID,
			DisplayName: member.DisplayName,
			Role:        member.Role,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": payload})
}

type memberPayload struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// leave завершает собственное членство обычного участника. Владелец получает
// 409 owner_cannot_leave независимо от наличия pending-передачи.
func (h membershipHandlers) leave(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Membership == nil || h.deps.Membership.Service == nil {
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

	result, err := h.deps.Membership.Service.Leave(r.Context(), membership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "выход из пространства не выполнен")
		return
	}

	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "membership_ended",
		"membership_id": result.MembershipID,
		"ended_at":      result.EndedAt,
		"purge_due_at":  result.PurgeDueAt,
	})
}

// remove исключает другого активного участника. Повторный запрос для уже
// завершённого членства возвращает membership_already_ended без изменений.
func (h membershipHandlers) remove(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Membership == nil || h.deps.Membership.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireFullMutation(w, r)
	if !ok {
		return
	}
	if !principal.IsOwner {
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только текущему владельцу")
		return
	}

	targetID := r.PathValue("id")
	var parsed pgtype.UUID
	if err := parsed.Scan(targetID); err != nil || !parsed.Valid {
		writeError(w, http.StatusNotFound, "not_found", "участник не найден")
		return
	}
	if bodyError := decodeOptionalJSONObject(w, r); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	result, err := h.deps.Membership.Service.Remove(r.Context(), membership.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	}, targetID)
	if err != nil {
		h.writeServiceError(w, err, "исключение участника не выполнено")
		return
	}

	status := "membership_ended"
	if result.AlreadyEnded {
		status = "membership_already_ended"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        status,
		"membership_id": result.MembershipID,
		"ended_at":      result.EndedAt,
		"purge_due_at":  result.PurgeDueAt,
	})
}

// writeServiceError переводит ошибки членства в безопасные HTTP-ответы.
func (h membershipHandlers) writeServiceError(w http.ResponseWriter, err error, message string) {
	switch {
	case errors.Is(err, membership.ErrNotOwner):
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только текущему владельцу")
	case errors.Is(err, membership.ErrNotActiveMember):
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только активному участнику")
	case errors.Is(err, membership.ErrOwnerCannotLeave):
		writeError(w, http.StatusConflict, "owner_cannot_leave",
			"владелец не может выйти без передачи владения или удаления пространства")
	case errors.Is(err, membership.ErrMemberNotFound):
		writeError(w, http.StatusNotFound, "not_found", "участник не найден")
	case errors.Is(err, membership.ErrCannotRemoveOwner):
		writeError(w, http.StatusConflict, "cannot_remove_owner",
			"владельца нельзя исключить")
	case errors.Is(err, membership.ErrMemberNotActive):
		writeError(w, http.StatusConflict, "member_not_active", "участник неактивен")
	case errors.Is(err, membership.ErrSpaceNotActive):
		writeError(w, http.StatusConflict, "space_inactive", "пространство неактивно")
	case errors.Is(err, membership.ErrCompositionLocked):
		writeError(w, http.StatusConflict, "ownership_transfer_pending",
			"изменение состава приостановлено незавершённой передачей владения")
	default:
		h.logError(message, err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
	}
}

func (h membershipHandlers) logError(message string, err error) {
	if h.deps.Logger == nil {
		return
	}
	h.deps.Logger.Error(message, slog.String("error", err.Error()))
}
