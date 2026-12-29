// Package app has the use cases of the Notification service.
package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/notification"
	"github.com/samuka7abr/larica/internal/notification/postgres"
)

// DefaultMaxAge is how old an event can be and still be worth a notice. A
// service that starts reading old topics must not tell old news.
const DefaultMaxAge = time.Hour

// Notices records what the customers have to be told. Sending is done apart,
// so that a slow provider does not hold a partition.
type Notices struct {
	maxAge time.Duration
	now    func() time.Time
}

// NewNotices receives the age limit of an event and the clock.
func NewNotices(maxAge time.Duration, now func() time.Time) *Notices {
	return &Notices{maxAge: maxAge, now: now}
}

// StatusChanged records the owner of the order and the notice of its new state.
func (n *Notices) StatusChanged(ctx context.Context, tx pgx.Tx, change notification.StatusChange) error {
	notice, tells := notification.ForStatus(change.Previous, change.Current, change.Reason)
	// The owner is kept even without a notice: the ones of other events wait for it.
	if err := postgres.SaveOrder(ctx, tx, change.OrderID, change.CustomerID, n.now()); err != nil {
		return err
	}
	if !tells {
		return nil
	}
	return n.record(ctx, tx, change.Event, notice)
}

// DriverNearby records the notice even if the owner of the order is not known
// yet: it comes from another topic, and can be ahead.
func (n *Notices) DriverNearby(ctx context.Context, tx pgx.Tx, event notification.Event) error {
	if err := postgres.SaveOrder(ctx, tx, event.OrderID, "", n.now()); err != nil {
		return err
	}
	return n.record(ctx, tx, event, notification.DriverNearby())
}

func (n *Notices) record(ctx context.Context, tx pgx.Tx, event notification.Event, notice notification.Notice) error {
	log := slog.With("order_id", event.OrderID, "event_id", event.ID, "kind", notice.Kind)
	now := n.now()
	if now.Sub(event.OccurredAt) > n.maxAge {
		log.InfoContext(ctx, "event too old, no notice")
		return nil
	}
	added, err := postgres.AddNotice(ctx, tx, event, notice, now)
	if err != nil {
		return err
	}
	if added {
		log.InfoContext(ctx, "notice recorded")
	} else {
		log.InfoContext(ctx, "order already has this notice")
	}
	return nil
}
