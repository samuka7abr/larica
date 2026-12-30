// Package pg stores deliveries and knows which drivers are busy.
package pg

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/delivery/adapters/events"
	"github.com/samuka7abr/larica/internal/delivery/adapters/pg/sqlcgen"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/outbox"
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

// Store is app.Store over Postgres.
type Store struct{ pool *pgxpool.Pool }

// NewStore uses an already migrated database.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// InTx runs do in a transaction of its own.
func (s *Store) InTx(ctx context.Context, do func(app.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(t pgx.Tx) error { return do(In(t)) })
}

// tx is app.Tx over one transaction.
type tx struct{ pgx.Tx }

// In is the deliveries inside a transaction that someone else ends.
func In(t pgx.Tx) app.Tx { return tx{t} }

// Publish puts the event in the outbox of the transaction.
func (t tx) Publish(ctx context.Context, eventID uuid.UUID, d domain.Delivery, event domain.Event) error {
	message, err := events.Encode(ctx, eventID, d, event)
	if err != nil {
		return err
	}
	return outbox.Write(ctx, t.Tx, message)
}

// Insert returns false when the order already has a delivery.
func (t tx) Insert(ctx context.Context, d domain.Delivery) (bool, error) {
	inserted, err := sqlcgen.New(t.Tx).InsertDelivery(ctx, sqlcgen.InsertDeliveryParams{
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
func (t tx) Lock(ctx context.Context, id uuid.UUID) (domain.Delivery, error) {
	return load(sqlcgen.New(t.Tx).GetDeliveryForUpdate(ctx, id))
}

// LockByOrder is Lock for whoever knows only the order.
func (t tx) LockByOrder(ctx context.Context, orderID uuid.UUID) (domain.Delivery, error) {
	return load(sqlcgen.New(t.Tx).GetDeliveryByOrderForUpdate(ctx, orderID))
}

// ReserveSearch picks a delivery whose next attempt is due, and sets the one
// after it. Until then no other instance picks the same delivery, although no
// lock is held. It returns delivery.ErrNotFound when none is due.
func (s *Store) ReserveSearch(ctx context.Context, now, nextAttempt time.Time) (domain.Delivery, error) {
	return load(sqlcgen.New(s.pool).ReserveSearch(ctx, sqlcgen.ReserveSearchParams{Now: now, NextAttempt: nextAttempt}))
}

// LockLatePickup is Lock for a delivery whose driver did not pick up in time.
// It skips those locked by others, and returns delivery.ErrNotFound when there
// is none left.
func (t tx) LockLatePickup(ctx context.Context, now time.Time) (domain.Delivery, error) {
	return load(sqlcgen.New(t.Tx).NextLatePickup(ctx, now))
}

// Active returns every delivery that has a driver.
func (s *Store) Active(ctx context.Context) ([]domain.Delivery, error) {
	rows, err := sqlcgen.New(s.pool).ListActive(ctx)
	if err != nil {
		return nil, fmt.Errorf("read active deliveries: %w", err)
	}
	active := make([]domain.Delivery, len(rows))
	for i, row := range rows {
		if active[i], err = load(row, nil); err != nil {
			return nil, err
		}
	}
	return active, nil
}

// Update stores a delivery that is locked by tx, and releases its driver when
// they are no longer needed.
func (t tx) Update(ctx context.Context, d domain.Delivery) error {
	queries := sqlcgen.New(t.Tx)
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
func (t tx) Occupy(ctx context.Context, driverID string, deliveryID uuid.UUID) error {
	occupied, err := sqlcgen.New(t.Tx).OccupyDriver(ctx, sqlcgen.OccupyDriverParams{DriverID: driverID, DeliveryID: deliveryID})
	if err != nil {
		return fmt.Errorf("occupy driver: %w", err)
	}
	if occupied == 0 {
		return domain.ErrDriverUnavailable
	}
	return nil
}

func load(row sqlcgen.Delivery, err error) (domain.Delivery, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Delivery{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Delivery{}, fmt.Errorf("read delivery: %w", err)
	}
	return domain.Delivery{
		Request: domain.Request{
			OrderID: row.OrderID,
			Pickup:  domain.Location{Latitude: row.PickupLatitude, Longitude: row.PickupLongitude},
			Dropoff: domain.Address{
				Text:     row.DropoffAddress,
				Location: domain.Location{Latitude: row.DropoffLatitude, Longitude: row.DropoffLongitude},
			},
			RequestedAt: row.RequestedAt.UTC(),
			Trace:       domain.Trace{Parent: row.Traceparent, State: row.Tracestate},
		},
		ID:            row.ID,
		Status:        domain.Status(row.Status),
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
