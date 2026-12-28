package testenv

import (
	"testing"
	"time"
)

// Eventually checks the condition until it returns nil, and fails the test
// with its last error if that takes longer than the timeout.
func Eventually(t testing.TB, timeout time.Duration, condition func() error) {
	t.Helper()
	deadline := time.After(timeout)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		err := condition()
		if err == nil {
			return
		}
		select {
		case <-tick.C:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-deadline:
			t.Fatalf("after %s: %v", timeout, err)
		}
	}
}
