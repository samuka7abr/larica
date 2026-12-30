package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery/domain"
)

// Store keeps the deliveries and knows which drivers are busy.
type Store interface {
	// InTx runs do in one transaction, rolled back if it returns an error.
	InTx(ctx context.Context, do func(Tx) error) error
	// ReserveSearch picks a delivery whose next attempt is due, and sets the one
	// after it. Until then no other instance picks the same delivery, although
	// no lock is held. It returns domain.ErrNotFound when none is due.
	ReserveSearch(ctx context.Context, now, nextAttempt time.Time) (domain.Delivery, error)
	// Active returns every delivery that has a driver.
	Active(ctx context.Context) ([]domain.Delivery, error)
}

// Tx is the deliveries inside one transaction. A locked delivery stays locked
// until it ends, and the Lock methods return domain.ErrNotFound when there is
// none.
type Tx interface {
	// Insert returns false when the order already has a delivery.
	Insert(ctx context.Context, d domain.Delivery) (bool, error)
	Lock(ctx context.Context, id uuid.UUID) (domain.Delivery, error)
	LockByOrder(ctx context.Context, orderID uuid.UUID) (domain.Delivery, error)
	// LockLatePickup is Lock for a delivery whose driver did not pick up in
	// time. It skips those locked by others.
	LockLatePickup(ctx context.Context, now time.Time) (domain.Delivery, error)
	// Occupy reserves the driver for the delivery. It returns
	// domain.ErrDriverUnavailable when they have another one.
	Occupy(ctx context.Context, driverID string, deliveryID uuid.UUID) error
	// Update stores a locked delivery, and releases its driver when they are no
	// longer needed.
	Update(ctx context.Context, d domain.Delivery) error
	// Publish puts the event in the outbox, to leave when the transaction commits.
	Publish(ctx context.Context, eventID uuid.UUID, d domain.Delivery, event domain.Event) error
}

// Index is where the drivers are. It can be erased or be wrong about who is
// free: the Store decides.
type Index interface {
	// Supports tells whether a location can be indexed.
	Supports(location domain.Location) bool
	// Nearest returns the available drivers around the point, the closest first.
	Nearest(ctx context.Context, point domain.Location, now time.Time) ([]string, error)
	// Remove hides the drivers from the searches until they ping again.
	Remove(ctx context.Context, drivers ...string) error
	// Store returns the position that is now the last one of the driver. If it
	// is not the one of the update, another connection of the same driver was
	// faster: nothing was written, and the update has to be compared with that one.
	Store(ctx context.Context, update Update) (domain.Position, error)
}

// Update is a new position of a driver.
type Update struct {
	DriverID string
	// Last is the position that Position was compared with, or zero.
	Last, Position domain.Position
	// Available drivers can be found by the search.
	Available bool
	// OrderID is the order that the driver is carrying, whose customer sees the
	// position. It is uuid.Nil if there is none.
	OrderID uuid.UUID
}
