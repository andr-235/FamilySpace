package membership

import (
	"testing"
	"time"
)

func TestRetentionPeriodIsExactlySevenHundredTwentyHours(t *testing.T) {
	t.Parallel()

	if RetentionPeriod != 30*24*time.Hour {
		t.Fatalf("RetentionPeriod = %s, ожидалось 720 часов", RetentionPeriod)
	}
}

func TestEndTimesAreUTCAndExact(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 10, 30, 15, 987654321, time.FixedZone("MSK", 3*60*60))
	endedAt, purgeDueAt := EndTimes(now)
	if endedAt.Location() != time.UTC || endedAt.Nanosecond()%1000 != 0 {
		t.Fatalf("ended_at = %s, ожидался UTC с микросекундной точностью", endedAt)
	}
	if got := purgeDueAt.Sub(endedAt); got != 720*time.Hour {
		t.Fatalf("purge_due_at - ended_at = %s, ожидалось ровно 720 часов", got)
	}
	if purgeDueAt.Location() != time.UTC {
		t.Fatalf("purge_due_at хранится в %s, ожидался UTC", purgeDueAt.Location())
	}
}
