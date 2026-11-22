package ownership

import (
	"testing"
	"time"
)

func TestExpiryIsExactlyTwentyFourHours(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 10, 30, 15, 123456789, time.FixedZone("MSK", 3*60*60))
	expires := Expiry(now)
	if got := expires.Sub(now.UTC().Truncate(time.Microsecond)); got != 24*time.Hour {
		t.Fatalf("срок передачи = %s, ожидалось ровно 24 часа", got)
	}
	if expires.Location() != time.UTC {
		t.Fatalf("срок передачи хранится в %s, ожидался UTC", expires.Location())
	}
	if expires.Nanosecond()%1000 != 0 {
		t.Fatalf("срок передачи содержит наносекунды: %d", expires.Nanosecond())
	}
}

func TestNowUsesUTCAndPostgresPrecision(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 10, 30, 15, 987654321, time.FixedZone("MSK", 3*60*60))
	service := NewWithClock(nil, func() time.Time { return now })
	got := service.Now()
	if got.Location() != time.UTC || got.Nanosecond()%1000 != 0 {
		t.Fatalf("Now() = %s, ожидался UTC с микросекундной точностью", got)
	}
}

func TestCancelOutcomeValues(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		outcome CancelOutcome
		want    string
	}{
		{CancelCancelled, "cancelled"},
		{CancelExpired, "expired"},
		{CancelNone, "none"},
	} {
		if string(test.outcome) != test.want {
			t.Fatalf("outcome %q, ожидался %q", test.outcome, test.want)
		}
	}
}
