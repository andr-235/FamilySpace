// Package httpapi собирает маршруты и middleware Core API.
//
// Сервис обслуживает пути без внешнего префикса: удаление /api выполняет
// gateway, поэтому /api/v1/info здесь отсутствует и даёт JSON 404.
package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/andr-235/familyspace/core/internal/health"
)

const maxRequestIDLength = 64

// Info — публичные сведения о сборке сервиса.
type Info struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// Deps — зависимости HTTP-слоя.
type Deps struct {
	Info    Info
	Checker *health.Checker
	Logger  *slog.Logger
	// Setup включает маршруты первоначальной настройки. nil означает, что
	// мастер не сконфигурирован и маршруты отвечают JSON 404.
	Setup *SetupDeps
	// Auth включает маршруты входа, текущего пользователя, выхода и смены
	// пароля. nil означает, что маршруты отвечают JSON 404.
	Auth *AuthDeps
	// Invitation включает маршруты приглашений. nil означает JSON 404.
	Invitation *InvitationDeps
	// Ownership включает маршруты передачи владения. nil означает JSON 404.
	Ownership *OwnershipDeps
	// Membership включает маршруты выхода и исключения. nil означает JSON 404.
	Membership *MembershipDeps
	// Notification включает маршрут уведомлений. nil означает JSON 404.
	Notification *NotificationDeps
	// Export включает маршруты создания и скачивания архива. nil означает
	// JSON 404.
	Export *ExportDeps
	// Deletion включает маршруты жизненного цикла удаления пространства. nil
	// означает JSON 404.
	Deletion *DeletionDeps
	// Internal включает внутренний маршрут проверки сессии Chat → Core. nil
	// означает JSON 404: без зависимости маршрут не публикуется.
	Internal *InternalDeps
}

// NewHandler создаёт маршрутизатор со служебными маршрутами сервиса.
func NewHandler(deps Deps) http.Handler {
	mux := http.NewServeMux()

	// Для каждого маршрута регистрируются GET-паттерн и общий путь: запрос
	// другим методом получает JSON-ошибку, а не текстовый ответ mux.
	get := func(path string, handler http.HandlerFunc) {
		mux.HandleFunc("GET "+path, handler)
		mux.HandleFunc(path, methodNotAllowed)
	}

	get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": health.StatusOK})
	})

	get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		report := deps.Checker.Evaluate(r.Context())
		logFailures(deps.Logger, r, report)
		writeJSON(w, statusCode(report), report)
	})

	get("/v1/info", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, deps.Info)
	})

	get("/v1/status", func(w http.ResponseWriter, r *http.Request) {
		report := deps.Checker.Evaluate(r.Context())
		logFailures(deps.Logger, r, report)
		writeJSON(w, statusCode(report), statusResponse{
			Service: deps.Info.Service,
			Version: deps.Info.Version,
			Status:  report.Status,
			Checks:  report.Checks,
		})
	})

	mux.HandleFunc("/", notFound)

	if deps.Setup != nil {
		registerSetupRoutes(mux, deps)
	}
	if deps.Auth != nil {
		registerAuthRoutes(mux, deps)
	}
	if deps.Invitation != nil {
		registerInvitationRoutes(mux, deps)
	}
	if deps.Ownership != nil {
		registerOwnershipRoutes(mux, deps)
	}
	if deps.Membership != nil {
		registerMembershipRoutes(mux, deps)
	}
	if deps.Notification != nil {
		registerNotificationRoutes(mux, deps)
	}
	if deps.Export != nil {
		registerExportRoutes(mux, deps)
	}
	if deps.Deletion != nil {
		registerDeletionRoutes(mux, deps)
	}
	if deps.Internal != nil {
		registerInternalRoutes(mux, deps)
	}

	return withRequestLogging(deps.Logger, mux)
}

// statusResponse — публичная сводка состояния без инфраструктурных деталей.
type statusResponse struct {
	Service string          `json:"service"`
	Version string          `json:"version"`
	Status  string          `json:"status"`
	Checks  []health.Result `json:"checks"`
}

func statusCode(report health.Report) int {
	if report.OK() {
		return http.StatusOK
	}
	return http.StatusServiceUnavailable
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "маршрут не найден")
}

func methodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "метод не поддерживается")
}

// errorBody — единый JSON-конверт ошибки.
type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Code: code, Message: message})
}

// logFailures пишет причину непройденных проверок; значения параметров
// конфигурации в журнал не попадают.
func logFailures(logger *slog.Logger, r *http.Request, report health.Report) {
	if report.OK() {
		return
	}
	notReady := make([]string, 0, len(report.Checks))
	for _, check := range report.Checks {
		if check.State != health.CheckOK {
			notReady = append(notReady, check.Name+": "+check.State)
		}
	}
	logger.Warn("проверки готовности не пройдены", "path", r.URL.Path, "failed", notReady)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	// Ошибка кодирования уже не меняет отправленный код ответа.
	_ = json.NewEncoder(w).Encode(body)
}

// withRequestLogging добавляет идентификатор запроса и пишет одну запись о
// каждом запросе: метод, путь, код, длительность.
func withRequestLogging(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := requestIDFromRequest(r)
		w.Header().Set("X-Request-ID", requestID)

		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		started := time.Now()
		next.ServeHTTP(recorder, r)

		logger.Info("http-запрос",
			"request_id", requestID,
			"method", r.Method,
			"path", requestLogPath(r.URL.Path),
			"status", recorder.status,
			"duration_ms", time.Since(started).Milliseconds(),
		)
	})
}

// requestLogPath редактирует одноразовый токен экспорта: путь
// /v1/export/{token} попадает в журнал без значения токена. Остальные пути
// логируются как есть.
func requestLogPath(path string) string {
	const exportPrefix = "/v1/export/"
	if strings.HasPrefix(path, exportPrefix) {
		return exportPrefix + "{token}"
	}
	return path
}

func requestIDFromRequest(r *http.Request) string {
	if id := strings.TrimSpace(r.Header.Get("X-Request-ID")); id != "" && len(id) <= maxRequestIDLength {
		return id
	}
	return newRequestID()
}

// newRequestID возвращает 128 бит из криптографического источника в hex.
// crypto/rand.Read по документации никогда не возвращает ошибку: при отказе
// источник завершает программу, поэтому запасной идентификатор по времени
// недостижим и не нужен.
func newRequestID() string {
	buffer := make([]byte, 16)
	_, _ = rand.Read(buffer)
	return hex.EncodeToString(buffer)
}

// statusRecorder запоминает код ответа для записи в журнал.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap отдаёт исходный ResponseWriter: net/http ищет поддержку Flush,
// Hijack и сроков записи через Unwrap, когда ResponseWriter обёрнут.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
