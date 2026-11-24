package auditretention

import (
	"errors"
	"testing"
	"time"
)

func TestOptionsNormalized(t *testing.T) {
	defaults := DefaultOptions()

	got := Options{}.normalized()
	if got != defaults {
		t.Fatalf("нулевые пределы = %+v, ожидались значения по умолчанию %+v", got, defaults)
	}

	got = Options{Retention: 30 * 24 * time.Hour, Interval: time.Minute, BatchSize: 10}.normalized()
	if got.Retention != 30*24*time.Hour {
		t.Fatalf("Retention = %s, ожидалось 30 суток", got.Retention)
	}
	if got.Interval != time.Minute {
		t.Fatalf("Interval = %s, ожидалась 1m", got.Interval)
	}
	if got.BatchSize != 10 {
		t.Fatalf("BatchSize = %d, ожидалось 10", got.BatchSize)
	}
	if got.PassTimeout != defaults.PassTimeout {
		t.Fatalf("незаданный PassTimeout не заменён значением по умолчанию: %s", got.PassTimeout)
	}
}

func TestDefaultRetentionIsNinetyDays(t *testing.T) {
	if got := DefaultOptions().Retention; got != 90*24*time.Hour {
		t.Fatalf("Retention = %s, ожидалось 90 × 24 часа", got)
	}
}

func TestProcessDueWithoutPool(t *testing.T) {
	if _, err := New(nil).ProcessDue(t.Context(), nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue без пула вернул %v, ожидалась ErrUnavailable", err)
	}
}
