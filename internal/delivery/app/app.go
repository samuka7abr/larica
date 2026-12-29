// Package app has the use cases of the Delivery service.
package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/events"
	"github.com/samuka7abr/larica/internal/delivery/postgres"
	"github.com/samuka7abr/larica/internal/platform/outbox"
)

// Service changes deliveries. Every change holds the lock of the delivery, so
// of two that compete, the second one sees the result of the first.
type Service struct {
	pool     *pgxpool.Pool
	timeouts delivery.Timeouts
	newID    func() uuid.UUID
	now      func() time.Time
}

// NewService receives the clock and the generator of delivery and event IDs.
func NewService(pool *pgxpool.Pool, timeouts delivery.Timeouts, newID func() uuid.UUID, now func() time.Time) *Service {
	return &Service{pool: pool, timeouts: timeouts, newID: newID, now: now}
}

// Request creates the delivery of an order, inside the transaction of the
// consumer. An order that has one, even cancelled, does not get another.
func (s *Service) Request(ctx context.Context, tx pgx.Tx, request delivery.Request) error {
	d := delivery.New(s.newID(), request, s.timeouts, s.timestamp())
	inserted, err := postgres.Insert(ctx, tx, d)
	if err != nil {
		return err
	}
	if !inserted {
		slog.InfoContext(ctx, "order already has a delivery, request ignored", "order_id", d.OrderID)
		return nil
	}
	slog.InfoContext(ctx, "delivery requested", "order_id", d.OrderID, "delivery_id", d.ID)
	return nil
}

// Cancel stops the delivery of an order that was cancelled, inside the
// transaction of the consumer. Many orders are cancelled before having one.
func (s *Service) Cancel(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) error {
	d, err := postgres.LockByOrder(ctx, tx, orderID)
	if errors.Is(err, delivery.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	err = s.apply(ctx, tx, d, (*delivery.Delivery).Cancel)
	if errors.Is(err, delivery.ErrWrongStatus) {
		slog.InfoContext(ctx, "delivery had already ended", "order_id", orderID, "delivery_id", d.ID, "status", d.Status)
		return nil
	}
	return err
}

// Assign gives a delivery to a driver. After delivery.ErrDriverUnavailable the
// next driver can be tried; after delivery.ErrWrongStatus there is nothing left
// to do.
func (s *Service) Assign(ctx context.Context, deliveryID uuid.UUID, driverID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		d, err := postgres.Lock(ctx, tx, deliveryID)
		if err != nil {
			return err
		}
		return s.apply(ctx, tx, d, func(d *delivery.Delivery, now time.Time) (delivery.Event, error) {
			event, err := d.Assign(driverID, s.timeouts, now)
			if err != nil {
				return nil, err
			}
			return event, postgres.Occupy(ctx, tx, driverID, deliveryID)
		})
	})
}

// ConfirmPickup records that the driver has the order. It returns
// delivery.ErrNotFound if the delivery was never theirs, and
// delivery.ErrWrongStatus if they have lost it.
func (s *Service) ConfirmPickup(ctx context.Context, driverID string, deliveryID uuid.UUID) error {
	return s.change(ctx, deliveryID, func(d *delivery.Delivery, now time.Time) (delivery.Event, error) {
		return d.ConfirmPickup(driverID, now)
	})
}

// ConfirmDelivery records that the customer has the order, and frees the
// driver. The errors are those of ConfirmPickup.
func (s *Service) ConfirmDelivery(ctx context.Context, driverID string, deliveryID uuid.UUID) error {
	return s.change(ctx, deliveryID, func(d *delivery.Delivery, now time.Time) (delivery.Event, error) {
		return d.ConfirmDelivery(driverID, now)
	})
}

// change locks a delivery and applies the transition in a transaction of its
// own.
func (s *Service) change(ctx context.Context, id uuid.UUID, transition transition) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		d, err := postgres.Lock(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.apply(ctx, tx, d, transition)
	})
}

// transition is a method of the domain.
type transition func(d *delivery.Delivery, now time.Time) (delivery.Event, error)

// apply changes a delivery locked by tx, and stores it with its event.
func (s *Service) apply(ctx context.Context, tx pgx.Tx, d delivery.Delivery, transition transition) error {
	previous := d.Status
	event, err := transition(&d, s.timestamp())
	if err != nil {
		return err
	}
	if event == nil && d.Status == previous {
		return nil // repeated
	}
	if err := postgres.Update(ctx, tx, d); err != nil {
		return err
	}
	log := slog.With("order_id", d.OrderID, "delivery_id", d.ID, "driver_id", d.DriverID)
	if event != nil {
		message, err := events.Encode(ctx, s.newID(), d, event)
		if err != nil {
			return err
		}
		if err := outbox.Write(ctx, tx, message); err != nil {
			return err
		}
		log = log.With("event_id", message.EventID)
	}
	if d.Status == previous {
		log.InfoContext(ctx, "driver arrived")
		return nil
	}
	log.InfoContext(ctx, "delivery "+string(d.Status))
	return nil
}

// timestamp has the precision of Postgres.
func (s *Service) timestamp() time.Time { return s.now().UTC().Truncate(time.Microsecond) }
