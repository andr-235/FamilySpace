package feederr

import (
	"net/http"
	"testing"
)

func TestCatalogCompleteAndUnique(t *testing.T) {
	codes := All()
	if len(codes) != 27 {
		t.Fatalf("кодов %d, ожидалось 27", len(codes))
	}
	seen := make(map[Code]struct{}, len(codes))
	for _, code := range codes {
		if code == "" {
			t.Fatal("пустой код в каталоге")
		}
		if _, exists := seen[code]; exists {
			t.Fatalf("дубликат кода %s", code)
		}
		seen[code] = struct{}{}
		if !IsKnown(code) {
			t.Fatalf("код %s отсутствует в публичном каталоге", code)
		}
		public, ok := PublicFor(code)
		if !ok {
			t.Fatalf("код %s не имеет публичного представления", code)
		}
		if public.Status < 400 || public.Status > 599 {
			t.Fatalf("код %s имеет недопустимый статус %d", code, public.Status)
		}
		if public.Message == "" {
			t.Fatalf("код %s имеет пустое сообщение", code)
		}
	}
}

func TestCatalogStatuses(t *testing.T) {
	cases := map[Code]int{
		VisibilityRequired:     http.StatusBadRequest,
		InvalidVisibility:      http.StatusBadRequest,
		VisibilityIrreversible: http.StatusConflict,
		PostTooLong:            http.StatusBadRequest,
		CommentTooLong:         http.StatusBadRequest,
		EmptyBody:              http.StatusBadRequest,
		InvalidUTF8:            http.StatusBadRequest,
		UnsafeLink:             http.StatusBadRequest,
		UnsupportedFormatting:  http.StatusBadRequest,
		FormattingTooComplex:   http.StatusBadRequest,
		PayloadTooLarge:        http.StatusRequestEntityTooLarge,
		InvalidFilter:          http.StatusBadRequest,
		InvalidQuery:           http.StatusBadRequest,
		InvalidCursor:          http.StatusBadRequest,
		CursorMismatch:         http.StatusBadRequest,
		InvalidReaction:        http.StatusBadRequest,
		ReactionLimit:          http.StatusConflict,
		ProtectedContributions: http.StatusConflict,
		DiscussionsNotAllowed:  http.StatusConflict,
		SpaceInactive:          http.StatusConflict,
		MembershipEnded:        http.StatusForbidden,
		InsufficientStorage:    http.StatusInsufficientStorage,
		Unavailable:            http.StatusServiceUnavailable,
		NotFound:               http.StatusNotFound,
		Forbidden:              http.StatusForbidden,
		Unauthenticated:        http.StatusUnauthorized,
		CSRFInvalid:            http.StatusForbidden,
	}
	for code, status := range cases {
		public, ok := PublicFor(code)
		if !ok {
			t.Fatalf("код %s отсутствует", code)
		}
		if public.Status != status {
			t.Fatalf("код %s: статус %d, ожидался %d", code, public.Status, status)
		}
	}
}

func TestUnknownCodeDoesNotLeak(t *testing.T) {
	code := Code("custom_internal_sql_123")
	if IsKnown(code) {
		t.Fatal("неизвестный код признан известным")
	}
	err := New(code)
	if err.Code != Unavailable {
		t.Fatalf("код = %s, ожидался unavailable", err.Code)
	}
	if err.Error() == "" {
		t.Fatal("пустое сообщение")
	}
}

func TestErrorDoesNotContainUserData(t *testing.T) {
	samples := []string{"секретный текст", "token=abc", "SELECT * FROM accounts", "user@example.com"}
	for _, code := range All() {
		message := New(code).Error()
		for _, sample := range samples {
			if sample != "" && contains(message, sample) {
				t.Fatalf("сообщение кода %s содержит пользовательские данные %q", code, sample)
			}
		}
	}
}

func contains(value, fragment string) bool {
	for i := 0; i+len(fragment) <= len(value); i++ {
		if value[i:i+len(fragment)] == fragment {
			return true
		}
	}
	return false
}
