// Package postgres stores deliveries and knows which drivers are busy.
package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/postgres/sqlcgen"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates every table used by the Delivery service. The stub that came
// before it had only those of the worker, in the same database.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := worker.Migrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "delivery", migrations)
}

// Insert returns false when the order already has a delivery.
func Insert(ctx context.Context, tx pgx.Tx, d delivery.Delivery) (bool, error) {
	inserted, err := sqlcgen.New(tx).InsertDelivery(ctx, sqlcgen.InsertDeliveryParams{
		ID:               d.ID,
		OrderID:          d.OrderID,
		Status:           string(d.Status),
		PickupLatitude:   d.Pickup.Latitude,
		PickupLongitude:  d.Pickup.Longitude,
		DropoffAddress:   d.Dropoff.Text,
		DropoffLatitude:  d.Dropoff.Location.Latitude,
		DropoffLongitude: d.Dropoff.Location.Longitude,
		Traceparent:      d.Trace.Parent,
		Tracestate:       d.Trace.State,
		RequestedAt:      d.RequestedAt,
		UpdatedAt:        d.UpdatedAt,
		DeadlineAt:       nullable(d.Deadline),
		NextAttemptAt:    nullable(d.NextAttempt),
	})
	if err != nil {
		return false, fmt.Errorf("insert delivery: %w", err)
	}
	return inserted == 1, nil
}

// Lock reads a delivery and holds it until tx ends. It returns
// delivery.ErrNotFound when there is none.
func Lock(ctx context.Context, tx pgx.Tx, id uuid.UUID) (delivery.Delivery, error) {
	return load(sqlcgen.New(tx).GetDeliveryForUpdate(ctx, id))
}

// LockByOrder is Lock for whoever knows only the order.
func LockByOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (delivery.Delivery, error) {
	return load(sqlcgen.New(tx).GetDeliveryByOrderForUpdate(ctx, orderID))
}

// ReserveSearch picks a delivery whose next attempt is due, and sets the one
// after it. Until then no other instance picks the same delivery, although no
// lock is held. It returns delivery.ErrNotFound when none is due.
func ReserveSearch(ctx context.Context, pool *pgxpool.Pool, now, nextAttempt time.Time) (delivery.Delivery, error) {
	return load(sqlcgen.New(pool).ReserveSearch(ctx, sqlcgen.ReserveSearchParams{Now: now, NextAttempt: nextAttempt}))
}

// LockLatePickup is Lock for a delivery whose driver did not pick up in time.
// It skips those locked by others, and returns delivery.ErrNotFound when there
// is none left.
func LockLatePickup(ctx context.Context, tx pgx.Tx, now time.Time) (delivery.Delivery, error) {
	return load(sqlcgen.New(tx).NextLatePickup(ctx, now))
}

// Active returns every delivery that has a driver.
func Active(ctx context.Context, pool *pgxpool.Pool) ([]delivery.Delivery, error) {
	rows, err := sqlcgen.New(pool).ListActive(ctx)
	if err != nil {
		return nil, fmt.Errorf("read active deliveries: %w", err)
	}
	active := make([]delivery.Delivery, len(rows))
	for i, row := range rows {
		if active[i], err = load(row, nil); err != nil {
			return nil, err
		}
	}
	return active, nil
}

// Update stores a delivery that is locked by tx, and releases its driver when
// they are no longer needed.
func Update(ctx context.Context, tx pgx.Tx, d delivery.Delivery) error {
	queries := sqlcgen.New(tx)
	err := queries.UpdateDelivery(ctx, sqlcgen.UpdateDeliveryParams{
		ID:            d.ID,
		Status:        string(d.Status),
		DriverID:      d.DriverID,
		FormerDrivers: d.FormerDrivers,
		UpdatedAt:     d.UpdatedAt,
		DeadlineAt:    nullable(d.Deadline),
		NextAttemptAt: nullable(d.NextAttempt),
		NearbyAt:      nullable(d.NearbyAt),
	})
	if err != nil {
		return fmt.Errorf("update delivery: %w", err)
	}
	if d.Active() {
		return nil
	}
	if err := queries.ReleaseDriver(ctx, d.ID); err != nil {
		return fmt.Errorf("release driver: %w", err)
	}
	return nil
}

// Occupy reserves the driver for the delivery. It returns
// delivery.ErrDriverUnavailable when they have another one. A concurrent
// attempt for the same driver waits for the first one to finish.
func Occupy(ctx context.Context, tx pgx.Tx, driverID string, deliveryID uuid.UUID) error {
	occupied, err := sqlcgen.New(tx).OccupyDriver(ctx, sqlcgen.OccupyDriverParams{DriverID: driverID, DeliveryID: deliveryID})
	if err != nil {
		return fmt.Errorf("occupy driver: %w", err)
	}
	if occupied == 0 {
		return delivery.ErrDriverUnavailable
	}
	return nil
}

func load(row sqlcgen.Delivery, err error) (delivery.Delivery, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return delivery.Delivery{}, delivery.ErrNotFound
	}
	if err != nil {
		return delivery.Delivery{}, fmt.Errorf("read delivery: %w", err)
	}
	return delivery.Delivery{
		Request: delivery.Request{
			OrderID: row.OrderID,
			Pickup:  delivery.Location{Latitude: row.PickupLatitude, Longitude: row.PickupLongitude},
			Dropoff: delivery.Address{
				Text:     row.DropoffAddress,
				Location: delivery.Location{Latitude: row.DropoffLatitude, Longitude: row.DropoffLongitude},
			},
			RequestedAt: row.RequestedAt.UTC(),
			Trace:       delivery.Trace{Parent: row.Traceparent, State: row.Tracestate},
		},
		ID:            row.ID,
		Status:        delivery.Status(row.Status),
		DriverID:      row.DriverID,
		FormerDrivers: row.FormerDrivers,
		Deadline:      timeOrZero(row.DeadlineAt),
		NextAttempt:   timeOrZero(row.NextAttemptAt),
		NearbyAt:      timeOrZero(row.NearbyAt),
		UpdatedAt:     row.UpdatedAt.UTC(),
	}, nil
}

func nullable(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}
