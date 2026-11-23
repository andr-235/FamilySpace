package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/andr-235/familyspace/core/internal/export"
	"github.com/andr-235/familyspace/core/internal/ratelimit"
)

// ExportDeps — зависимости маршрутов экспорта.
type ExportDeps struct {
	Service *export.Service
	// Limiter ограничивает частоту создания экспорта на аккаунт. nil
	// отключает ограничение только в тестах, не в production-сборке.
	Limiter *ratelimit.Limiter
}

// registerExportRoutes добавляет создание архива и одноразовое скачивание.
// Оба маршрута доступны полной сессии и export_only: исключённый аккаунт
// получает только собственные данные.
func registerExportRoutes(mux *http.ServeMux, deps Deps) {
	handlers := exportHandlers{deps: deps}

	mux.HandleFunc("POST /v1/export", handlers.create)
	mux.HandleFunc("GET /v1/export/{token}", handlers.download)
	// GET-шаблон в net/http обслуживает и HEAD. Отдельный HEAD-маршрут
	// перехватывает его до download: проверка наличия не должна погашать
	// одноразовый токен.
	mux.HandleFunc("HEAD /v1/export/{token}", setupMethodNotAllowed(http.MethodGet))

	mux.HandleFunc("/v1/export", setupMethodNotAllowed(http.MethodPost))
	mux.HandleFunc("/v1/export/{token}", setupMethodNotAllowed(http.MethodGet))
}

type exportHandlers struct {
	deps Deps
}

// create собирает новый артефакт и возвращает одноразовый токен. account_id в
// теле не принимается: личность берётся только из серверной сессии.
func (h exportHandlers) create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.deps.Auth == nil || h.deps.Export == nil || h.deps.Export.Service == nil {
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
	if h.deps.Export.Limiter != nil {
		if retryAfter, allowed := h.deps.Export.Limiter.Allow(principal.AccountID); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(retryAfter)))
			writeError(w, http.StatusTooManyRequests, "rate_limited",
				"слишком много запросов на создание экспорта")
			return
		}
	}
	if bodyError := decodeOptionalJSONObject(w, r); bodyError != nil {
		writeError(w, bodyError.status, bodyError.code, bodyError.message)
		return
	}

	created, err := h.deps.Export.Service.Create(r.Context(), principal.AccountID)
	switch {
	case errors.Is(err, export.ErrAuthorityExpired):
		writeError(w, http.StatusForbidden, "export_not_available",
			"срок полномочий на экспорт истёк")
		return
	case errors.Is(err, export.ErrUnauthenticated):
		writeError(w, http.StatusUnauthorized, "unauthenticated",
			"требуется действующая сессия")
		return
	case errors.Is(err, export.ErrBusy):
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(30*time.Second)))
		writeError(w, http.StatusTooManyRequests, "rate_limited",
			"экспорт уже выполняется, повторите позже")
		return
	case errors.Is(err, export.ErrTooLarge):
		h.logError("экспорт превысил предел размера", err)
		writeError(w, http.StatusRequestEntityTooLarge, "export_too_large",
			"архив превышает допустимый размер")
		return
	case err != nil:
		h.logError("экспорт не создан", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable",
			"сервис временно недоступен")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"status":     "export_created",
		"token":      created.Token,
		"created_at": created.CreatedAt,
		"expires_at": created.ExpiresAt,
		// Путь относительно Core API: gateway добавляет внешний префикс /api.
		"download_path": "/v1/export/" + created.Token,
	})
}

// download погашает токен и передаёт ZIP потоком. Ответ не кэшируется и не
// передаёт referrer: токен находится в пути и не должен попасть в чужие
// журналы. Повторный запрос той же ссылкой получает 404.
func (h exportHandlers) download(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if h.deps.Auth == nil || h.deps.Export == nil || h.deps.Export.Service == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	auth := authHandlers{deps: h.deps}
	principal, ok := auth.requireSession(w, r)
	if !ok {
		return
	}

	// Срок покрывает и погашение токена, и чтение тела объекта: обрыв
	// соединения или зависшее хранилище не должны удерживать обработчик
	// бесконечно.
	ctx, cancel := context.WithTimeout(r.Context(), h.deps.Export.Service.DownloadTimeout())
	defer cancel()

	download, err := h.deps.Export.Service.Redeem(ctx, principal.AccountID, r.PathValue("token"))
	switch {
	case errors.Is(err, export.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "экспорт не найден или уже использован")
		return
	case errors.Is(err, export.ErrUnauthenticated):
		writeError(w, http.StatusUnauthorized, "unauthenticated", "требуется действующая сессия")
		return
	case err != nil:
		h.logError("экспорт не выдан", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	defer func() { _ = download.Body.Close() }()

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="familyspace-export.zip"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if download.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(download.Size, 10))
	}
	w.WriteHeader(http.StatusOK)
	written, copyErr := io.Copy(w, download.Body)
	if copyErr != nil {
		h.logError("экспорт передан не полностью", copyErr)
		return
	}
	if download.Size >= 0 && written != download.Size {
		h.logError("экспорт передан не полностью",
			fmt.Errorf("записано %d из %d байт", written, download.Size))
	}
}

func (h exportHandlers) logError(message string, err error) {
	if h.deps.Logger == nil {
		return
	}
	h.deps.Logger.Error(message, slog.String("error", err.Error()))
}
