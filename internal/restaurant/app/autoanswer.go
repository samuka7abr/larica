package app

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

// How often an idle loop looks for orders.
const autoAnswerInterval = 200 * time.Millisecond

// AutoAnswer answers the orders by itself, so that a demo runs without anyone
// clicking. It goes through the same rules as an answer by HTTP.
type AutoAnswer struct {
	approvals  *Approvals
	delay      time.Duration
	rejectRate float64
}

// NewAutoAnswer answers each order after delay, rejecting a share of them, from
// 0 to 1.
func NewAutoAnswer(approvals *Approvals, delay time.Duration, rejectRate float64) *AutoAnswer {
	return &AutoAnswer{approvals: approvals, delay: delay, rejectRate: rejectRate}
}

// Run answers until ctx is done. A failure is tried again.
func (a *AutoAnswer) Run(ctx context.Context) error {
	for {
		answered, err := a.Next(ctx)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "automatic answer failed, trying again", "error", err)
		}
		if answered {
			continue
		}
		if err := backoff.Wait(ctx, autoAnswerInterval); err != nil {
			return err
		}
	}
}

// Next answers the oldest order that is due, and returns false if there is none.
// Instances running together take different orders.
func (a *AutoAnswer) Next(ctx context.Context) (bool, error) {
	var answered bool
	err := pgx.BeginFunc(ctx, a.approvals.pool, func(tx pgx.Tx) error {
		now := a.approvals.now()
		approval, err := postgres.LockNextPending(ctx, tx, now, now.Add(-a.delay))
		if errors.Is(err, restaurant.ErrOrderNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if rand.Float64() < a.rejectRate { //nolint:gosec // a demo does not need to be unpredictable
			answered, err = approval.Reject(restaurant.TooBusy, now)
		} else {
			answered, err = a.approvals.acceptOrRefuse(ctx, tx, &approval)
		}
		if err != nil || !answered {
			return err
		}
		return a.approvals.save(ctx, tx, approval)
	})
	return answered && err == nil, err
}
