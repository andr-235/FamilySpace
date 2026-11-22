package httpapi

import (
	"net/http"

	"github.com/andr-235/familyspace/core/internal/session"
)

// requireFullMutation применяет общую границу изменяющих запросов разделов
// 5–8: Host, ровно один Origin, JSON, серверная сессия, CSRF сессии и полный
// scope. export_only не получает доступа к управлению составом и владением.
func (h authHandlers) requireFullMutation(w http.ResponseWriter, r *http.Request) (session.Principal, bool) {
	if !h.available(w, r) || !h.requireOrigin(w, r) || !h.requireJSON(w, r) {
		return session.Principal{}, false
	}
	principal, ok := h.authenticate(w, r)
	if !ok {
		return session.Principal{}, false
	}
	if !h.requireSessionCSRF(w, r, principal) {
		return session.Principal{}, false
	}
	if principal.Scope != session.ScopeFull {
		writeError(w, http.StatusForbidden, "forbidden",
			"действие недоступно в режиме экспорта")
		return session.Principal{}, false
	}
	return principal, true
}

// requireSession проверяет сессию без требования полного scope: уведомления
// доступны и в export_only.
func (h authHandlers) requireSession(w http.ResponseWriter, r *http.Request) (session.Principal, bool) {
	if !h.available(w, r) {
		return session.Principal{}, false
	}
	return h.authenticate(w, r)
}
