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
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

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
	updated, err := s.store.UpdateTx(ctx, tx, orderID, func(o *order.Order) ([]order.Event, error) {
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
	slog.InfoContext(ctx, "order advanced", "order_id", orderID, "status", updated.Status)
	return nil
}
