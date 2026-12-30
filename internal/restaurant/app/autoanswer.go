package app

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

const (
	// How often an idle loop looks for orders.
	autoAnswerInterval = 200 * time.Millisecond
	// autoAnswerLoops is how many orders are answered at the same time. One at
	// a time does not keep up with 100 orders/s.
	autoAnswerLoops = 4
)

// AutoAnswer answers the orders by itself, so that a demo runs without anyone
// clicking. It goes through the same rules as an answer by HTTP.
type AutoAnswer struct {
	approvals  *Approvals
	delay      time.Duration
	rejectRate float64
	wake       backoff.Signal
}

// NewAutoAnswer answers each order after delay, rejecting a share of them, from
// 0 to 1.
func NewAutoAnswer(approvals *Approvals, delay time.Duration, rejectRate float64) *AutoAnswer {
	return &AutoAnswer{approvals: approvals, delay: delay, rejectRate: rejectRate, wake: backoff.NewSignal()}
}

// Wake makes an idle loop look for orders now.
func (a *AutoAnswer) Wake() { a.wake.Set() }

// Run answers until ctx is done. A failure is tried again.
func (a *AutoAnswer) Run(ctx context.Context) error {
	var loops sync.WaitGroup
	for range autoAnswerLoops {
		loops.Go(func() { a.loop(ctx) })
	}
	loops.Wait()
	return ctx.Err()
}

func (a *AutoAnswer) loop(ctx context.Context) {
	for {
		answered, err := a.Next(ctx)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "automatic answer failed, trying again", "error", err)
		}
		if answered && ctx.Err() == nil {
			continue
		}
		if a.wake.Wait(ctx, autoAnswerInterval) != nil {
			return
		}
	}
}

// Next answers the oldest order that is due, and returns false if there is none.
// Instances running together take different orders.
func (a *AutoAnswer) Next(ctx context.Context) (bool, error) {
	var answered bool
	err := a.approvals.store.InTx(ctx, func(tx Tx) error {
		now := a.approvals.now()
		approval, err := tx.LockNextPending(ctx, now, now.Add(-a.delay))
		if errors.Is(err, domain.ErrOrderNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if rand.Float64() < a.rejectRate { //nolint:gosec // a demo does not need to be unpredictable
			answered, err = approval.Reject(domain.TooBusy, now)
		} else {
			answered, err = a.approvals.acceptOrRefuse(ctx, tx, &approval, now)
		}
		if err != nil || !answered {
			return err
		}
		return a.approvals.save(ctx, tx, approval)
	})
	return answered && err == nil, err
}
