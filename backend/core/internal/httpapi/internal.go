package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/andr-235/familyspace/core/internal/session"
)

const (
	// InternalSecretHeader — заголовок сервисного секрета. Секрет и токен
	// пользовательской сессии — разные сущности; токен передаётся в теле, а не
	// в URL, чтобы не попасть в журналы и историю HTTP.
	InternalSecretHeader = "X-Internal-Secret"

	// internalMaxBodyBytes ограничивает тело внутреннего запроса: один токен
	// сессии занимает 43 байта, запас нужен только для JSON-обёртки.
	internalMaxBodyBytes = 4 << 10
	// internalMaxTokenLength отсекает заведомо невозможный токен до запроса в
	// PostgreSQL, не раскрывая, существует ли сессия.
	internalMaxTokenLength = 512
)

// InternalDeps — зависимости внутреннего маршрута Chat → Core API.
type InternalDeps struct {
	Sessions *session.Service
	Secret   string
}

// internalValidateRequest — принятый контракт внутренней проверки.
type internalValidateRequest struct {
	SessionToken string `json:"session_token"`
}

// internalValidateResponse — минимальный ответ: только идентификаторы, роль и
// срок действия. Логин, имя, хеши, токены и иные персональные данные сюда не
// входят.
type internalValidateResponse struct {
	AccountID string    `json:"account_id"`
	SpaceID   string    `json:"space_id"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
}

func registerInternalRoutes(mux *http.ServeMux, deps Deps) {
	handlers := internalHandlers{deps: deps}
	mux.HandleFunc("POST /_internal/v1/sessions/validate", handlers.validateSession)
	mux.HandleFunc("/_internal/v1/sessions/validate", setupMethodNotAllowed(http.MethodPost))
}

type internalHandlers struct {
	deps Deps
}

// validateSession проверяет сервисный секрет, тело запроса и пользовательскую
// сессию существующей серверной моделью. Маршрут не создаёт сессию и не
// продлевает абсолютный срок; обращение учитывается как активность так же, как
// любой другой аутентифицированный запрос (last_seen_at не чаще раза в час).
func (h internalHandlers) validateSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	if h.deps.Internal == nil || h.deps.Internal.Secret == "" {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	// Секрет проверяется до чтения тела и до обращения к базе: неверный
	// сервисный вызов не получает никаких сведений о пользовательской сессии.
	values := r.Header.Values(InternalSecretHeader)
	if len(values) != 1 || !constantTimeSecretEqual(values[0], h.deps.Internal.Secret) {
		writeError(w, http.StatusUnauthorized, "invalid_service_secret", "сервисная авторизация не пройдена")
		return
	}

	if !isJSONContentType(r.Header.Get("Content-Type")) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
			"требуется Content-Type application/json")
		return
	}

	var request internalValidateRequest
	if bodyError := decodeInternalBody(w, r, &request); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}
	if request.SessionToken == "" || len(request.SessionToken) > internalMaxTokenLength {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return
	}
	if h.deps.Internal.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	principal, err := h.deps.Internal.Sessions.Authenticate(r.Context(), request.SessionToken)
	switch {
	case errors.Is(err, session.ErrInvalid):
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return
	case err != nil:
		// Ошибка базы не превращается в 401: Chat должен отличать отказ
		// зависимости от недействительной сессии.
		h.deps.Logger.Error("внутренняя проверка сессии не выполнена", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}

	// export_only не даёт доступа к общему пространству, поэтому внутренний
	// контракт, рассчитанный на пространство, отвечает отказом. Сессия при
	// этом действительна, и 403 не маскируется под 401.
	if principal.Scope != session.ScopeFull || principal.MembershipID == "" || principal.SpaceID == "" {
		writeError(w, http.StatusForbidden, "forbidden", "доступ к пространству недоступен")
		return
	}

	role := "member"
	if principal.IsOwner {
		role = "owner"
	}

	writeJSON(w, http.StatusOK, internalValidateResponse{
		AccountID: principal.AccountID,
		SpaceID:   principal.SpaceID,
		Role:      role,
		ExpiresAt: sessionExpiresAt(principal),
	})
}

// decodeInternalBody читает строгий JSON: одно тело, известные поля, предел
// размера. Ошибка не содержит значений запроса.
func decodeInternalBody(w http.ResponseWriter, r *http.Request, destination any) *bodyError {
	limited := http.MaxBytesReader(w, r.Body, internalMaxBodyBytes)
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
			message: "тело запроса должно быть JSON-объектом с полем session_token",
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

// constantTimeSecretEqual сравнивает секрет за постоянное время и не
// раскрывает длину через ранний выход по первому несовпадению.
func constantTimeSecretEqual(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

// sessionExpiresAt возвращает фактический срок действия: ближайшее из
// абсолютного срока и окна бездействия. Внутренняя проверка не меняет
// absolute_expires_at.
func sessionExpiresAt(principal session.Principal) time.Time {
	idle := principal.LastSeenAt.Add(session.IdleTimeout)
	if principal.AbsoluteExpiresAt.Before(idle) {
		return principal.AbsoluteExpiresAt.UTC()
	}
	return idle.UTC()
}
