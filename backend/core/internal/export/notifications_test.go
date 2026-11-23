package export

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/notification"
)

func decodePayload(t *testing.T, raw json.RawMessage) map[string]string {
	t.Helper()

	var payload map[string]string
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("payload не является объектом строк: %v (%s)", err, raw)
	}
	return payload
}

func TestNotificationPayloadAllowlistDropsUnsafeFields(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{
		"reason":"excluded",
		"access":"export_only",
		"purge_due_at":"2026-12-22T10:00:00Z",
		"password":"correct horse battery staple",
		"token":"raw-token",
		"login":"owner",
		"nested":{"secret":"value"},
		"extra":"unknown"
	}`)

	payload := decodePayload(t, safeNotificationPayload(notification.KindMembershipExcluded, raw))
	if len(payload) != 3 {
		t.Fatalf("payload содержит %d полей: %v", len(payload), payload)
	}
	for field, want := range map[string]string{
		"reason":       "excluded",
		"access":       "export_only",
		"purge_due_at": "2026-12-22T10:00:00Z",
	} {
		if payload[field] != want {
			t.Fatalf("%s = %q, ожидалось %q", field, payload[field], want)
		}
	}
	encoded := string(safeNotificationPayload(notification.KindMembershipExcluded, raw))
	for _, forbidden := range []string{"password", "token", "login", "nested", "secret", "extra"} {
		if strings.Contains(encoded, forbidden) {
			t.Fatalf("payload содержит запрещённое поле %q: %s", forbidden, encoded)
		}
	}
}

func TestNotificationPayloadAllowlistValidatesValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		kind  string
		raw   string
		empty bool
	}{
		{
			name:  "неизвестный тип не экспортирует payload",
			kind:  "future_notification",
			raw:   `{"reason":"excluded"}`,
			empty: true,
		},
		{
			name:  "чужое поле известного типа отбрасывается",
			kind:  notification.KindOwnershipTransferConfirmed,
			raw:   `{"role":"owner","account_id":"0f0e0d0c"}`,
			empty: false,
		},
		{
			name:  "недопустимая роль отбрасывается",
			kind:  notification.KindOwnershipTransferConfirmed,
			raw:   `{"role":"admin"}`,
			empty: true,
		},
		{
			name:  "время с часовым поясом не считается UTC",
			kind:  notification.KindOwnershipTransferRequested,
			raw:   `{"expires_at":"2026-12-22T10:00:00+03:00"}`,
			empty: true,
		},
		{
			name:  "время без даты отбрасывается",
			kind:  notification.KindMembershipExcluded,
			raw:   `{"reason":"excluded","purge_due_at":"tomorrow"}`,
			empty: false,
		},
		{
			name:  "вложенное значение в разрешённом поле отбрасывается",
			kind:  notification.KindOwnershipTransferCancelled,
			raw:   `{"reason":{"value":"cancelled"}}`,
			empty: true,
		},
		{
			name:  "payload не объект отбрасывается",
			kind:  notification.KindMembershipExcluded,
			raw:   `["excluded"]`,
			empty: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload := decodePayload(t, safeNotificationPayload(test.kind, json.RawMessage(test.raw)))
			if test.empty && len(payload) != 0 {
				t.Fatalf("payload должен быть пустым: %v", payload)
			}
			if !test.empty && len(payload) == 0 {
				t.Fatal("payload не должен быть пустым")
			}
		})
	}
}

func TestNotificationPayloadPolicyCoversKnownKinds(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		notification.KindOwnershipTransferRequested,
		notification.KindOwnershipTransferConfirmed,
		notification.KindOwnershipTransferCancelled,
		notification.KindOwnershipTransferExpired,
		notification.KindMembershipExcluded,
		notification.KindSpaceDeletionStarted,
		notification.KindSpaceDeletionCancelled,
	} {
		if _, ok := notificationPayloadPolicy[kind]; !ok {
			t.Fatalf("для типа %q нет политики экспорта", kind)
		}
	}
}
