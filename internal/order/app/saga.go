package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/postgres"
	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

const expirationInterval = time.Second

// Saga advances the orders with the replies of the other services.
type Saga struct {
	store    *postgres.Store
	timeouts order.Timeouts
	now      func() time.Time
}

// NewSaga receives the clock.
func NewSaga(store *postgres.Store, timeouts order.Timeouts, now func() time.Time) *Saga {
	return &Saga{store: store, timeouts: timeouts, now: now}
}

// Apply gives a reply to an order, inside the transaction of the consumer.
func (s *Saga) Apply(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, reply order.Reply) error {
	var previous order.Status
	updated, err := s.store.UpdateTx(ctx, tx, orderID, func(o *order.Order) ([]order.Event, error) {
		previous = o.Status
		return o.Handle(reply, s.timeouts, timestamp(s.now))
	})
	switch {
	case errors.Is(err, order.ErrUnexpectedReply):
		slog.InfoContext(ctx, "reply ignored", "order_id", orderID, "reason", err)
		return nil
	case errors.Is(err, order.ErrNotFound):
		return fmt.Errorf("%w: %w", consumer.ErrInvalid, err)
	case err != nil:
		return err
	}
	// A late approval asks for a refund and leaves the order as it was. The
	// commit comes later: if it fails, the next attempt counts again.
	if updated.Status != previous {
		observe(updated)
	}
	slog.InfoContext(ctx, "order advanced", "order_id", orderID, "status", updated.Status)
	return nil
}

// RunExpiration gives up on the steps that got no reply in time, until ctx is
// done. The deadlines are in the database, so a restart only delays them, and
// every instance can run it.
func (s *Saga) RunExpiration(ctx context.Context) error {
	for {
		if _, err := s.ExpireAll(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "expiration failed, trying again", "error", err)
		}
		if err := backoff.Wait(ctx, expirationInterval); err != nil {
			return err
		}
	}
}

// ExpireAll handles every order whose deadline has passed.
func (s *Saga) ExpireAll(ctx context.Context) (expired int, err error) {
	for {
		now := timestamp(s.now)
		o, err := s.store.UpdateExpired(ctx, now, func(o *order.Order) ([]order.Event, error) { return o.Expire(now) })
		if errors.Is(err, order.ErrNotFound) {
			return expired, nil
		}
		if err != nil {
			return expired, err
		}
		expired++
		observe(o)
		slog.InfoContext(ctx, "order expired", "order_id", o.ID, "status", o.Status, "reason", o.CancelReason)
	}
}
