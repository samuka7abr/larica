package backoff_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/backoff"
)

func TestExponential(t *testing.T) {
	e := backoff.Exponential{Min: 100 * time.Millisecond, Max: time.Second}
	steps := []time.Duration{100, 200, 400, 800, 1000, 1000}
	for range 100 {
		steps = append(steps, 1000) // far enough to catch an overflow
	}
	for i, step := range steps {
		step *= time.Millisecond
		if got := e.Next(); got < step/2 || got > step {
			t.Fatalf("attempt %d waits %s, want between %s and %s", i, got, step/2, step)
		}
	}
}

func TestWait(t *testing.T) {
	if err := backoff.Wait(t.Context(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := backoff.Wait(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestSignalWakesBeforeTheInterval(t *testing.T) {
	signal := backoff.NewSignal()
	signal.Set()
	signal.Set() // counts as one, and does not block

	if err := signal.Wait(t.Context(), time.Hour); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := signal.Wait(ctx, time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second wait: %v, want the deadline", err)
	}
	if err := signal.Wait(t.Context(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
}
