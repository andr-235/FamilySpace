package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/andr-235/familyspace/core/internal/membership"
	"github.com/andr-235/familyspace/core/internal/ownership"
)

func lifecycleTestHandler() http.Handler {
	return NewHandler(Deps{
		Info:         Info{Service: testService},
		Checker:      passingChecker(),
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Auth:         &AuthDeps{},
		Ownership:    &OwnershipDeps{},
		Membership:   &MembershipDeps{},
		Notification: &NotificationDeps{},
	})
}

func TestLifecycleRoutesMethodNotAllowed(t *testing.T) {
	t.Parallel()

	handler := lifecycleTestHandler()
	tests := []struct {
		method string
		path   string
		allow  string
	}{
		{method: http.MethodPut, path: "/v1/ownership-transfer", allow: "GET, POST, DELETE"},
		{method: http.MethodPatch, path: "/v1/ownership-transfer", allow: "GET, POST, DELETE"},
		{method: http.MethodGet, path: "/v1/ownership-transfer/confirm", allow: http.MethodPost},
		{method: http.MethodDelete, path: "/v1/ownership-transfer/confirm", allow: http.MethodPost},
		{method: http.MethodGet, path: "/v1/membership/leave", allow: http.MethodPost},
		{method: http.MethodPost, path: "/v1/members/11111111-1111-1111-1111-111111111111", allow: http.MethodDelete},
		{method: http.MethodPost, path: "/v1/notifications", allow: http.MethodGet},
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

func TestLifecycleRoutesWithoutDepsAre404(t *testing.T) {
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
		{method: http.MethodPost, path: "/v1/ownership-transfer"},
		{method: http.MethodPost, path: "/v1/ownership-transfer/confirm"},
		{method: http.MethodDelete, path: "/v1/ownership-transfer"},
		{method: http.MethodPost, path: "/v1/membership/leave"},
		{method: http.MethodDelete, path: "/v1/members/11111111-1111-1111-1111-111111111111"},
		{method: http.MethodGet, path: "/v1/notifications"},
	}
	for _, test := range tests {
		recorder := doRequest(handler, test.method, test.path, nil)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s %s вернул %d, ожидался 404", test.method, test.path, recorder.Code)
		}
		assertField(t, decodeBody(t, recorder), "code", "not_found")
	}
}

func TestLifecycleRoutesWithoutAuthAre503(t *testing.T) {
	t.Parallel()

	handler := NewHandler(Deps{
		Info:         Info{Service: testService},
		Checker:      passingChecker(),
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Ownership:    &OwnershipDeps{},
		Membership:   &MembershipDeps{},
		Notification: &NotificationDeps{},
	})

	tests := []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/v1/ownership-transfer"},
		{method: http.MethodPost, path: "/v1/ownership-transfer/confirm"},
		{method: http.MethodDelete, path: "/v1/ownership-transfer"},
		{method: http.MethodPost, path: "/v1/membership/leave"},
		{method: http.MethodDelete, path: "/v1/members/11111111-1111-1111-1111-111111111111"},
		{method: http.MethodGet, path: "/v1/notifications"},
	}
	for _, test := range tests {
		recorder := doRequest(handler, test.method, test.path, nil)
		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s вернул %d, ожидался 503", test.method, test.path, recorder.Code)
		}
		assertField(t, decodeBody(t, recorder), "code", "unavailable")
	}
}

func TestOwnershipErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		err    error
		status int
		code   string
	}{
		{ownership.ErrNotOwner, http.StatusForbidden, "forbidden"},
		{ownership.ErrNotTarget, http.StatusForbidden, "forbidden"},
		{ownership.ErrNotParticipant, http.StatusForbidden, "forbidden"},
		{ownership.ErrInvalidPassword, http.StatusUnauthorized, "invalid_credentials"},
		{ownership.ErrSpaceNotActive, http.StatusConflict, "space_inactive"},
		{ownership.ErrTransferPending, http.StatusConflict, "ownership_transfer_pending"},
		{ownership.ErrTransferNotPending, http.StatusConflict, "ownership_transfer_not_pending"},
		{ownership.ErrTransferExpired, http.StatusConflict, "ownership_transfer_expired"},
		{ownership.ErrTransferConflict, http.StatusConflict, "ownership_transfer_conflict"},
		{ownership.ErrNoTarget, http.StatusConflict, "ownership_transfer_unavailable"},
		{ownership.ErrUnavailable, http.StatusServiceUnavailable, "unavailable"},
	}
	handler := ownershipHandlers{deps: Deps{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		handler.writeServiceError(recorder, test.err, "тест")
		if recorder.Code != test.status {
			t.Fatalf("%v: код = %d, ожидался %d", test.err, recorder.Code, test.status)
		}
		assertField(t, decodeBody(t, recorder), "code", test.code)
	}
}

func TestMembershipErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		err    error
		status int
		code   string
	}{
		{membership.ErrNotOwner, http.StatusForbidden, "forbidden"},
		{membership.ErrNotActiveMember, http.StatusForbidden, "forbidden"},
		{membership.ErrOwnerCannotLeave, http.StatusConflict, "owner_cannot_leave"},
		{membership.ErrMemberNotFound, http.StatusNotFound, "not_found"},
		{membership.ErrCannotRemoveOwner, http.StatusConflict, "cannot_remove_owner"},
		{membership.ErrMemberNotActive, http.StatusConflict, "member_not_active"},
		{membership.ErrSpaceNotActive, http.StatusConflict, "space_inactive"},
		{membership.ErrCompositionLocked, http.StatusConflict, "ownership_transfer_pending"},
		{membership.ErrUnavailable, http.StatusServiceUnavailable, "unavailable"},
	}
	handler := membershipHandlers{deps: Deps{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		handler.writeServiceError(recorder, test.err, "тест")
		if recorder.Code != test.status {
			t.Fatalf("%v: код = %d, ожидался %d", test.err, recorder.Code, test.status)
		}
		assertField(t, decodeBody(t, recorder), "code", test.code)
	}
}
