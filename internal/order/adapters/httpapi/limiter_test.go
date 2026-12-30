package httpapi

import (
	"testing"
	"time"
)

func TestIdleCustomersAreForgotten(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := newLimiter(1, func() time.Time { return now })
	for _, customer := range []string{"alice", "bob"} {
		l.wait(customer)
	}

	now = now.Add(time.Minute)
	l.wait("carol")
	if len(l.full) != 1 {
		t.Errorf("remembers %d customers, want only carol", len(l.full))
	}
}
