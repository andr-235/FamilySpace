package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andr-235/familyspace/core/internal/csrf"
	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/recovery"
	"github.com/andr-235/familyspace/core/internal/session"
	"github.com/andr-235/familyspace/core/internal/setup"
)

const (
	// setupMaxBodyBytes ограничивает тело настройки: пароль до 1024 символов
	// (до 4096 байт) и поля владельца помещаются с запасом.
	setupMaxBodyBytes = 8 << 10
)

// SetupDeps — зависимости маршрутов первоначальной настройки. nil отключает
// маршруты: служебная сборка без настройки отвечает на них JSON 404.
type SetupDeps struct {
	Service *setup.Service
	// Sessions — общий механизм сессий. После настройки он выдаёт владельцу
	// ту же сессию, что и обычный вход.
	Sessions *session.Service
	Issuer   *csrf.Issuer
	Access   SetupAccess
	Limiter  *SetupLimiter
}

// registerSetupRoutes добавляет три маршрута мастера и JSON 405 для остальных
// методов. После настройки те же маршруты отвечают 404 из обработчиков.
func registerSetupRoutes(mux *http.ServeMux, deps Deps) {
	handlers := setupHandlers{deps: deps}

	mux.HandleFunc("GET /v1/setup/status", handlers.status)
	mux.HandleFunc("GET /v1/setup/csrf", handlers.issueCSRF)
	mux.HandleFunc("POST /v1/setup", handlers.create)

	mux.HandleFunc("/v1/setup/status", setupMethodNotAllowed(http.MethodGet))
	mux.HandleFunc("/v1/setup/csrf", setupMethodNotAllowed(http.MethodGet))
	mux.HandleFunc("/v1/setup", setupMethodNotAllowed(http.MethodPost))
}

type setupHandlers struct {
	deps Deps
}

// status сообщает, что мастер доступен. После настройки маршрут скрыт.
func (h setupHandlers) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "setup_required"})
}

// issueCSRF выдаёт доавторизационную пару cookie + токен на 15 минут.
func (h setupHandlers) issueCSRF(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) {
		return
	}

	value, token, err := h.deps.Setup.Issuer.Issue()
	if err != nil {
		h.internalError(w, err)
		return
	}
	setSetupCookie(w, r, csrf.CookieName, value, int(csrf.TTL/time.Second))
	writeJSON(w, http.StatusOK, map[string]string{"csrf_token": token})
}

// create проверяет Host, состояние настройки, Origin, content type, лимит,
// CSRF и данные владельца, затем создаёт владельца, пространство и членство
// одной транзакцией.
func (h setupHandlers) create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.available(w, r) {
		return
	}

	origins := r.Header.Values("Origin")
	if len(origins) != 1 || !h.deps.Setup.Access.AllowsOrigin(origins[0]) {
		writeError(w, http.StatusForbidden, "origin_not_allowed",
			"изменяющий запрос должен приходить с разрешённого локального origin")
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
			"требуется Content-Type application/json")
		return
	}

	if retryAfter, allowed := h.deps.Setup.Limiter.Allow(clientKey(r)); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retryAfter)))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "слишком много попыток настройки")
		return
	}

	request, bodyError := decodeSetupRequest(w, r)
	if bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	cookie, err := r.Cookie(csrf.CookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusForbidden, "csrf_invalid", "csrf-токен отсутствует или недействителен")
		return
	}
	if err := h.deps.Setup.Issuer.Verify(cookie.Value, request.CSRFToken); err != nil {
		writeError(w, http.StatusForbidden, "csrf_invalid", "csrf-токен отсутствует или недействителен")
		return
	}

	input, err := setup.Normalize(request.Login, request.DisplayName, request.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	hash, err := password.Hash(input.Password)
	if err != nil {
		h.internalError(w, err)
		return
	}

	// Коды создаются до транзакции и показываются только в этом ответе.
	// Повторно получить тот же набор нельзя: после настройки мастер отвечает
	// 404, а перевыпуск создаёт новый набор.
	codes, err := recovery.GenerateSet()
	if err != nil {
		h.internalError(w, err)
		return
	}

	result, err := h.deps.Setup.Service.CreateOwner(r.Context(), setup.Owner{
		Login:         input.Login,
		DisplayName:   input.DisplayName,
		PasswordHash:  hash,
		RecoveryCodes: codes,
	})
	switch {
	case errors.Is(err, setup.ErrConfigured):
		// Проигравший конкурентный запрос видит то же, что и любой запрос
		// после настройки: мастер скрыт.
		setupNotFound(w)
		return
	case errors.Is(err, setup.ErrConflict):
		// Конфликт логина возможен в гонке с запросом, который уже завершил
		// настройку. Тогда мастер для клиента закрыт так же, как при любом
		// запросе после настройки.
		configured, checkErr := h.deps.Setup.Service.Configured(r.Context())
		if checkErr != nil {
			h.unavailable(w, checkErr)
			return
		}
		if configured {
			setupNotFound(w)
			return
		}
		writeError(w, http.StatusConflict, "setup_conflict", "настройка не выполнена")
		return
	case errors.Is(err, recovery.ErrCodeSet):
		h.internalError(w, err)
		return
	case err != nil:
		h.unavailable(w, err)
		return
	}

	clearSetupCookie(w, r, csrf.CookieName)

	displayCodes := make([]string, 0, len(codes))
	for _, code := range codes {
		displayCodes = append(displayCodes, code.Display())
	}
	response := map[string]any{
		"status":         "configured",
		"login":          input.Login,
		"display_name":   input.DisplayName,
		"recovery_codes": displayCodes,
	}
	if h.deps.Setup.Sessions == nil {
		h.deps.Logger.Warn("сервис сессий не сконфигурирован после настройки")
	} else {
		tokens, err := h.deps.Setup.Sessions.Issue(r.Context(), result.AccountID, session.ScopeFull)
		if err != nil {
			// Настройка уже зафиксирована: отказ выдачи сессии не отменяет её.
			h.deps.Logger.Warn("сессия владельца не создана после настройки", "error", err.Error())
		} else {
			setSessionCookie(w, r, tokens.Token)
			response["csrf_token"] = tokens.CSRFToken
		}
	}

	writeJSON(w, http.StatusCreated, response)
}

// available объединяет проверку Host и состояния настройки. Возвращает false,
// если ответ уже записан: недопустимый Host и завершённая настройка дают
// одинаковый JSON 404.
func (h setupHandlers) available(w http.ResponseWriter, r *http.Request) bool {
	if !h.deps.Setup.Access.AllowsHost(r.Host) {
		setupNotFound(w)
		return false
	}
	configured, err := h.deps.Setup.Service.Configured(r.Context())
	if err != nil {
		h.unavailable(w, err)
		return false
	}
	if configured {
		setupNotFound(w)
		return false
	}
	return true
}

func (h setupHandlers) unavailable(w http.ResponseWriter, err error) {
	h.deps.Logger.Error("настройка недоступна", "error", err.Error())
	writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
}

func (h setupHandlers) internalError(w http.ResponseWriter, err error) {
	h.deps.Logger.Error("ошибка настройки", "error", err.Error())
	writeError(w, http.StatusInternalServerError, "internal_error", "настройка не выполнена")
}

func setupNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	writeError(w, http.StatusNotFound, "not_found", "маршрут не найден")
}

func setupMethodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "метод не поддерживается")
	}
}

// setupRequest — принятый контракт POST /v1/setup. Неизвестные поля
// отклоняются, чтобы клиент не считал принятыми данные, которых сервер не
// понимает.
type setupRequest struct {
	CSRFToken   string `json:"csrf_token"`
	Login       string `json:"login"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

type bodyError struct {
	status  int
	code    string
	message string
}

func decodeSetupRequest(w http.ResponseWriter, r *http.Request) (setupRequest, *bodyError) {
	limited := http.MaxBytesReader(w, r.Body, setupMaxBodyBytes)
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()

	var request setupRequest
	if err := decoder.Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return setupRequest{}, &bodyError{
				status:  http.StatusRequestEntityTooLarge,
				code:    "request_too_large",
				message: "тело запроса слишком велико",
			}
		}
		return setupRequest{}, &bodyError{
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			message: "тело запроса должно быть JSON-объектом с полями csrf_token, login, display_name, password",
		}
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return setupRequest{}, &bodyError{
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			message: "в теле запроса должен быть ровно один JSON-объект",
		}
	}
	return request, nil
}

func isJSONContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && strings.EqualFold(mediaType, "application/json")
}

// clientKey возвращает адрес прямого соединения без порта. Proxy-заголовки
// (X-Forwarded-For, Forwarded, X-Real-IP) не читаются: они не являются
// доказательством происхождения запроса.
func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

// requestIsSecure определяет исходную схему запроса. Gateway Caddy —
// единственная точка входа: он сам выставляет X-Forwarded-Proto и игнорирует
// значение от клиента. Заголовок влияет только на атрибут Secure, поэтому его
// подмена не даёт доступа — браузер просто не отправит cookie по HTTP.
func requestIsSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if comma := strings.IndexByte(proto, ','); comma >= 0 {
		proto = proto[:comma]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func setSetupCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	setCookieWithPath(w, r, name, value, "/", maxAge)
}

// setCookieWithPath задаёт общие атрибуты защищённой cookie. Path задаётся
// вызывающим кодом: recovery grant использует тот же Path=/, что и остальные
// cookie, потому что gateway удаляет внешний префикс /api.
func setCookieWithPath(w http.ResponseWriter, r *http.Request, name, value, path string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		// Без Domain cookie принадлежит только текущему хосту. Secure
		// включается при TLS на сервере или по X-Forwarded-Proto: https от
		// gateway; на loopback без HTTPS браузер не отправил бы такую cookie.
		Secure: requestIsSecure(r),
	})
}

func clearSetupCookie(w http.ResponseWriter, r *http.Request, name string) {
	setSetupCookie(w, r, name, "", -1)
}

// setSessionCookie устанавливает cookie серверной сессии с абсолютным сроком
// 30 дней. Все остальные атрибуты задаёт setSetupCookie.
func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	setSetupCookie(w, r, session.CookieName, token, int(session.AbsoluteTimeout/time.Second))
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	setSetupCookie(w, r, session.CookieName, "", -1)
}
