// Package backoff waits between attempts without outliving a context.
package backoff

import (
	"context"
	"math/rand/v2"
	"time"
)

// Wait returns early, with the error of ctx, when ctx is done.
func Wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Exponential doubles the delay in each attempt, from Min to Max. The zero
// value of its counter is ready to use.
type Exponential struct {
	Min, Max time.Duration
	attempt  int
}

// Next returns the delay before the next attempt. It is random, between half
// and all of the current step, so that instances do not retry in lockstep.
func (e *Exponential) Next() time.Duration {
	step := e.Max
	if shifted := e.Min << min(e.attempt, 30); shifted > 0 && shifted < e.Max {
		step = shifted
	}
	e.attempt++
	return step/2 + rand.N(step/2+1) //nolint:gosec // jitter does not need to be unpredictable
}
