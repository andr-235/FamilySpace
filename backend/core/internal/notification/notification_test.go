package notification

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPayloadJSONIsObjectAndRejectsUnsupportedValues(t *testing.T) {
	t.Parallel()

	raw, err := payloadJSON(map[string]any{"reason": "excluded", "purge_due_at": "2026-12-22T10:00:00Z"})
	if err != nil {
		t.Fatalf("payloadJSON вернул ошибку: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("payload не JSON-объект: %v", err)
	}
	if decoded["reason"] != "excluded" {
		t.Fatalf("payload потерял reason: %s", raw)
	}

	if _, err := payloadJSON(map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatal("payloadJSON принял несериализуемое значение")
	}
	if strings.Contains(string(raw), "password") {
		t.Fatalf("payload содержит запрещённое поле: %s", raw)
	}
}

func TestNotificationKindsAreStable(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		KindOwnershipTransferRequested,
		KindOwnershipTransferConfirmed,
		KindOwnershipTransferCancelled,
		KindOwnershipTransferExpired,
		KindMembershipExcluded,
		KindSpaceDeletionStarted,
		KindSpaceDeletionCancelled,
	} {
		if kind == "" || strings.Contains(kind, " ") {
			t.Fatalf("некорректный тип уведомления %q", kind)
		}
	}
}
