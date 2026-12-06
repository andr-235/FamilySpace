package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/spacedeletion"
)

// DeletionDeps — зависимости маршрутов жизненного цикла удаления пространства.
type DeletionDeps struct {
	Service *spacedeletion.Service
}

// registerDeletionRoutes добавляет запуск, отмену и чтение состояния удаления.
func registerDeletionRoutes(mux *http.ServeMux, deps Deps) {
	handlers := deletionHandlers{deps: deps}

	mux.HandleFunc("POST /v1/space/deletion", handlers.start)
	mux.HandleFunc("DELETE /v1/space/deletion", handlers.cancel)
	mux.HandleFunc("GET /v1/space/deletion", handlers.status)

	mux.HandleFunc("/v1/space/deletion",
		setupMethodNotAllowed(http.MethodGet+", "+http.MethodPost+", "+http.MethodDelete))
}

type deletionHandlers struct {
	deps Deps
}

// start запускает удаление. Требуется полная сессия текущего владельца,
// разрешённый Origin, JSON, CSRF и повторное подтверждение пароля.
func (h deletionHandlers) start(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w) {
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

	var request deletionPasswordRequest
	if bodyError := decodeAuthBody(w, r, &request, "current_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	deletion, err := h.deps.Deletion.Service.Start(r.Context(), spacedeletion.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	}, request.CurrentPassword)
	if err != nil {
		h.writeServiceError(w, err, "удаление пространства не запущено")
		return
	}

	writeJSON(w, http.StatusOK, newDeletionCommandResponse("space_deletion_started", deletion))
}

// cancel отменяет удаление до начала очистки.
func (h deletionHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w) {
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

	var request deletionPasswordRequest
	if bodyError := decodeAuthBody(w, r, &request, "current_password"); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	deletion, err := h.deps.Deletion.Service.Cancel(r.Context(), spacedeletion.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	}, request.CurrentPassword)
	if err != nil {
		h.writeServiceError(w, err, "удаление пространства не отменено")
		return
	}

	writeJSON(w, http.StatusOK, newDeletionCommandResponse("space_deletion_cancelled", deletion))
}

// status возвращает состояние удаления собственного пространства. Данные
// чужого пространства не запрашиваются: идентификатор берётся из сессии.
// Проверка при запросе фиксирует durable-переход в purging, если плановая дата
// уже наступила; удаление данных выполняет планировщик.
func (h deletionHandlers) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w) {
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireSession(w, r)
	if !ok {
		return
	}
	if principal.Scope != session.ScopeFull || principal.MembershipID == "" {
		writeError(w, http.StatusForbidden, "forbidden",
			"состояние удаления доступно только действующему участнику")
		return
	}

	// Сбой проверки не мешает чтению состояния: переход повторит планировщик,
	// а срок очистки — «не ранее», поэтому задержка контракт не нарушает.
	// Диагностическая запись здесь удалена: HTTP-слой не может доказать
	// безопасную категорию причины и не выводит сырые ошибки (design §10.3).
	if _, err := h.deps.Deletion.Service.CheckDue(r.Context(), principal.SpaceID); err != nil {
		// Намеренно без записи: см. комментарий выше.
	}

	deletion, err := h.deps.Deletion.Service.Status(r.Context(), spacedeletion.Actor{
		AccountID:    principal.AccountID,
		MembershipID: principal.MembershipID,
		SpaceID:      principal.SpaceID,
	})
	if err != nil {
		h.writeServiceError(w, err, "состояние удаления не прочитано")
		return
	}

	writeJSON(w, http.StatusOK, newDeletionState(deletion))
}

func (h deletionHandlers) available(w http.ResponseWriter) bool {
	if h.deps.Auth == nil || h.deps.Deletion == nil || h.deps.Deletion.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return false
	}
	return true
}

func (h deletionHandlers) writeServiceError(w http.ResponseWriter, err error, message string) {
	switch {
	case errors.Is(err, spacedeletion.ErrNotOwner):
		writeError(w, http.StatusForbidden, "forbidden",
			"действие доступно только текущему владельцу")
	case errors.Is(err, spacedeletion.ErrInvalidPassword):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "неверный пароль")
	case errors.Is(err, spacedeletion.ErrNotActive):
		writeError(w, http.StatusConflict, "deletion_already_pending",
			"удаление пространства уже запущено")
	case errors.Is(err, spacedeletion.ErrNotPending):
		writeError(w, http.StatusConflict, "deletion_not_pending",
			"удаление пространства не запущено")
	case errors.Is(err, spacedeletion.ErrIrreversible):
		writeError(w, http.StatusConflict, "deletion_irreversible",
			"очистка уже началась, отмена невозможна")
	default:
		// Ошибка операции может содержать внутренние детали, поэтому в журнал
		// попадает только неизменённое общее сообщение обработчика.
		if h.deps.Logger != nil {
			h.deps.Logger.Error(message)
		}
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
	}
}

type deletionPasswordRequest struct {
	CurrentPassword string `json:"current_password"`
}

type deletionCommandResponse struct {
	Status            string     `json:"status"`
	State             string     `json:"state"`
	DeletionStartedAt *time.Time `json:"deletion_started_at"`
	PurgeNotBefore    *time.Time `json:"purge_not_before"`
	PurgeEffectiveAt  *time.Time `json:"purge_effective_at"`
	PurgeStartedAt    *time.Time `json:"purge_started_at"`
	PurgedAt          *time.Time `json:"purged_at"`
}

func newDeletionCommandResponse(status string, deletion spacedeletion.Deletion) deletionCommandResponse {
	return deletionCommandResponse{
		Status:            status,
		State:             deletion.State,
		DeletionStartedAt: deletion.DeletionStartedAt,
		PurgeNotBefore:    deletion.PurgeNotBefore,
		PurgeEffectiveAt:  deletion.PurgeEffectiveAt,
		PurgeStartedAt:    deletion.PurgeStartedAt,
		PurgedAt:          deletion.PurgedAt,
	}
}

type deletionState struct {
	State             string     `json:"state"`
	DeletionStartedAt *time.Time `json:"deletion_started_at"`
	PurgeNotBefore    *time.Time `json:"purge_not_before"`
	PurgeEffectiveAt  *time.Time `json:"purge_effective_at"`
	PurgeStartedAt    *time.Time `json:"purge_started_at"`
	PurgedAt          *time.Time `json:"purged_at"`
}

func newDeletionState(deletion spacedeletion.Deletion) deletionState {
	return deletionState{
		State:             deletion.State,
		DeletionStartedAt: deletion.DeletionStartedAt,
		PurgeNotBefore:    deletion.PurgeNotBefore,
		PurgeEffectiveAt:  deletion.PurgeEffectiveAt,
		PurgeStartedAt:    deletion.PurgeStartedAt,
		PurgedAt:          deletion.PurgedAt,
	}
}
