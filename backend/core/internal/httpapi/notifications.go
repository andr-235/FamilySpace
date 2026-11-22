package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/andr-235/familyspace/core/internal/notification"
)

// NotificationDeps — зависимости маршрута уведомлений.
type NotificationDeps struct {
	Service *notification.Service
}

// registerNotificationRoutes добавляет GET /v1/notifications. Маршрут доступен
// полной сессии и export_only: исключённый аккаунт видит причину и срок
// хранения, но не получает доступа к пространству.
func registerNotificationRoutes(mux *http.ServeMux, deps Deps) {
	handlers := notificationHandlers{deps: deps}

	mux.HandleFunc("GET /v1/notifications", handlers.list)
	mux.HandleFunc("/v1/notifications", setupMethodNotAllowed(http.MethodGet))
}

type notificationHandlers struct {
	deps Deps
}

func (h notificationHandlers) list(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Notification == nil || h.deps.Notification.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireSession(w, r)
	if !ok {
		return
	}

	items, err := h.deps.Notification.Service.List(r.Context(), principal.AccountID)
	if err != nil {
		if h.deps.Logger != nil {
			h.deps.Logger.Error("уведомления не прочитаны", slog.String("error", err.Error()))
		}
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	response := notificationListResponse{Notifications: make([]notificationPayload, 0, len(items))}
	for _, item := range items {
		response.Notifications = append(response.Notifications, notificationPayload{
			ID:        item.ID,
			SpaceID:   item.SpaceID,
			Kind:      item.Kind,
			Payload:   item.Payload,
			CreatedAt: item.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, response)
}

type notificationListResponse struct {
	Notifications []notificationPayload `json:"notifications"`
}

type notificationPayload struct {
	ID        string          `json:"id"`
	SpaceID   string          `json:"space_id,omitempty"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}
