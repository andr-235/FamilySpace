package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func invitationTestHandler() http.Handler {
	return NewHandler(Deps{
		Info:       Info{Service: testService},
		Checker:    passingChecker(),
		Logger:     slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Auth:       &AuthDeps{},
		Invitation: &InvitationDeps{},
	})
}

func TestInvitationRoutesMethodNotAllowed(t *testing.T) {
	t.Parallel()

	handler := invitationTestHandler()
	tests := []struct {
		method string
		path   string
		allow  string
	}{
		{method: http.MethodGet, path: "/v1/invitations", allow: http.MethodPost},
		{method: http.MethodPut, path: "/v1/invitations", allow: http.MethodPost},
		{method: http.MethodPost, path: "/v1/invitations/current", allow: http.MethodGet + ", " + http.MethodDelete},
		{method: http.MethodPut, path: "/v1/invitations/current", allow: http.MethodGet + ", " + http.MethodDelete},
		{method: http.MethodGet, path: "/v1/invitations/activate", allow: http.MethodPost},
		{method: http.MethodDelete, path: "/v1/invitations/activate", allow: http.MethodPost},
	}

	for _, test := range tests {
		test := test
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			t.Parallel()

			recorder := doRequest(handler, test.method, test.path, nil)
			if recorder.Code != http.StatusMethodNotAllowed {
				t.Fatalf("код = %d, ожидался 405 (%s)", recorder.Code, recorder.Body.String())
			}
			if allow := recorder.Header().Get("Allow"); allow != test.allow {
				t.Fatalf("Allow = %q, ожидался %q", allow, test.allow)
			}
			if cache := recorder.Header().Get("Cache-Control"); cache != "no-store" {
				t.Fatalf("Cache-Control = %q, ожидался no-store", cache)
			}
			assertField(t, decodeBody(t, recorder), "code", "method_not_allowed")
		})
	}
}

func TestInvitationRoutesWithoutDepsAre404(t *testing.T) {
	t.Parallel()

	handler := NewHandler(Deps{
		Info:    Info{Service: testService},
		Checker: passingChecker(),
		Logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})

	tests := []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/v1/invitations"},
		{method: http.MethodDelete, path: "/v1/invitations/current"},
		{method: http.MethodPost, path: "/v1/invitations/activate"},
	}
	for _, test := range tests {
		recorder := doRequest(handler, test.method, test.path, nil)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s %s вернул %d, ожидался 404", test.method, test.path, recorder.Code)
		}
		assertField(t, decodeBody(t, recorder), "code", "not_found")
	}
}

func TestInvitationRoutesWithoutAuthAre503(t *testing.T) {
	t.Parallel()

	handler := NewHandler(Deps{
		Info:       Info{Service: testService},
		Checker:    passingChecker(),
		Logger:     slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Invitation: &InvitationDeps{},
	})

	tests := []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/v1/invitations"},
		{method: http.MethodDelete, path: "/v1/invitations/current"},
		{method: http.MethodPost, path: "/v1/invitations/activate"},
	}
	for _, test := range tests {
		recorder := doRequest(handler, test.method, test.path, nil)
		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s вернул %d, ожидался 503", test.method, test.path, recorder.Code)
		}
		assertField(t, decodeBody(t, recorder), "code", "unavailable")
	}
}

func TestDecodeOptionalJSONObject(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "пустое тело", body: "", wantStatus: 0},
		{name: "пустой объект", body: `{}`, wantStatus: 0},
		{name: "неизвестное поле", body: `{"token":"x"}`, wantStatus: http.StatusBadRequest},
		{name: "null", body: `null`, wantStatus: http.StatusBadRequest},
		{name: "массив", body: `[]`, wantStatus: http.StatusBadRequest},
		{name: "два объекта", body: `{}{}`, wantStatus: http.StatusBadRequest},
		{name: "не JSON", body: `token=x`, wantStatus: http.StatusBadRequest},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(http.MethodPost, "/v1/invitations", strings.NewReader(test.body))
			recorder := httptest.NewRecorder()
			bodyError := decodeOptionalJSONObject(recorder, request)
			if test.wantStatus == 0 {
				if bodyError != nil {
					t.Fatalf("тело отклонено: %+v", bodyError)
				}
				return
			}
			if bodyError == nil || bodyError.status != test.wantStatus {
				t.Fatalf("ответ = %+v, ожидался статус %d", bodyError, test.wantStatus)
			}
		})
	}
}

func TestDecodeOptionalJSONObjectTooLarge(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/v1/invitations",
		strings.NewReader(`{"padding":"`+strings.Repeat("x", invitationMaxBodyBytes)+`"}`))
	recorder := httptest.NewRecorder()
	bodyError := decodeOptionalJSONObject(recorder, request)
	if bodyError == nil || bodyError.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("ответ = %+v, ожидался 413", bodyError)
	}
}

func TestInvitationRejectsForeignHost(t *testing.T) {
	t.Parallel()

	// Публичный allowlist Host по-прежнему проверяется до тела и сессии:
	// недопустимый Host не отличается от неизвестного маршрута.
	handler := invitationTestHandler()
	request := httptest.NewRequest(http.MethodPost, "/v1/invitations", nil)
	request.Host = "evil.example"
	request.Header.Set("Origin", "http://evil.example")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("код = %d, ожидался 404 (%s)", recorder.Code, recorder.Body.String())
	}
	if body := decodeBody(t, recorder); body["code"] != "not_found" {
		t.Fatalf("код ошибки = %v, ожидался not_found", body["code"])
	}
}
