package httpapi

import (
	"errors"
	"net/http"

	"github.com/andr-235/familyspace/chat/internal/coresession"
)

// SessionCookieName — cookie пользовательской сессии Core API. Chat не создаёт
// и не изменяет её: значение только передаётся внутреннему маршруту проверки.
const SessionCookieName = "fs_session"

// SessionDeps — зависимости защищённых маршрутов Chat. Validator nil означает,
// что проверка сессии не сконфигурирована и защищённые маршруты отвечают 503.
type SessionDeps struct {
	Validator *coresession.Client
}

func registerSessionRoutes(mux *http.ServeMux, deps Deps) {
	handlers := sessionHandlers{deps: deps}
	mux.HandleFunc("GET /v1/session-check", handlers.sessionCheck)
	mux.HandleFunc("/v1/session-check", sessionMethodNotAllowed)
}

type sessionHandlers struct {
	deps Deps
}

// sessionCheck — минимальный защищённый диагностический маршрут. Он
// подтверждает только факт успешной проверки и не возвращает пользовательские
// данные, идентификаторы, роль или токены.
func (h sessionHandlers) sessionCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := h.requireSession(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"session": "validated",
	})
}

// requireSession — общий механизм защищённого запроса Chat: на каждом запросе
// выполняется новая проверка в Core API без локального кэша. Недействительная
// сессия даёт 401, export_only — 403, недоступность Core и ошибка сервисной
// авторизации — 503. Идентификаторы, роль и срок из Core не сохраняются.
func (h sessionHandlers) requireSession(w http.ResponseWriter, r *http.Request) (coresession.Result, bool) {
	if h.deps.Session == nil || h.deps.Session.Validator == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return coresession.Result{}, false
	}

	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return coresession.Result{}, false
	}

	result, err := h.deps.Session.Validator.Validate(r.Context(), cookie.Value)
	switch {
	case err == nil:
		return result, true
	case errors.Is(err, coresession.ErrInvalidSession):
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return coresession.Result{}, false
	case errors.Is(err, coresession.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "доступ к пространству недоступен")
		return coresession.Result{}, false
	case errors.Is(err, coresession.ErrServiceAuth):
		// Ошибка конфигурации не маскируется под недействительную сессию
		// пользователя и не раскрывает секрет.
		h.deps.Logger.Error("сервисная авторизация Chat → Core не пройдена")
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return coresession.Result{}, false
	default:
		h.deps.Logger.Warn("проверка сессии Core API недоступна", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return coresession.Result{}, false
	}
}

func sessionMethodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "метод не поддерживается")
}
