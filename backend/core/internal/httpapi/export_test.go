package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func TestRequestLoggingRedactsExportToken(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	handler := NewHandler(Deps{Checker: passingChecker(), Logger: logger})

	token := strings.Repeat("A", 43)
	response := doRequest(handler, http.MethodGet, "/v1/export/"+token, nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("GET /v1/export/{token} без зависимостей вернул %d", response.Code)
	}

	recorded := logs.String()
	if strings.Contains(recorded, token) {
		t.Fatalf("журнал содержит токен экспорта: %s", recorded)
	}
	if !strings.Contains(recorded, "/v1/export/{token}") {
		t.Fatalf("журнал не содержит редактированный путь: %s", recorded)
	}
}

func TestRequestLogPathLeavesOtherPathsUnchanged(t *testing.T) {
	tests := map[string]string{
		"/v1/export":           "/v1/export",
		"/v1/export/":          "/v1/export/{token}",
		"/v1/exports/token":    "/v1/exports/token",
		"/v1/notifications":    "/v1/notifications",
		"/v1/export/a/b":       "/v1/export/{token}",
		"/v1/export/secret-42": "/v1/export/{token}",
	}
	for path, want := range tests {
		if got := requestLogPath(path); got != want {
			t.Errorf("requestLogPath(%q) = %q, ожидалось %q", path, got, want)
		}
	}
}
