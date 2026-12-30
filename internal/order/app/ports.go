package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order/domain"
)

// Store keeps the orders together with the events that they cause. On its own,
// each write is one transaction.
type Store interface {
	Tx
	// Create returns domain.ErrDuplicateKey, and stores nothing, when the
	// customer already used the key.
	Create(ctx context.Context, o *domain.Order, request domain.Request, events []domain.Event) error
	Get(ctx context.Context, id uuid.UUID) (*domain.Order, error)
	// FindByKey also returns the hash of the request that created the order.
	FindByKey(ctx context.Context, customerID, key string) (*domain.Order, []byte, error)
	// UpdateExpired is Update for the order whose deadline passed first. It skips
	// those locked by others.
	UpdateExpired(ctx context.Context, now time.Time, change domain.Change) (*domain.Order, error)
	// OldestOpen returns, for each status that is not final and has orders, since
	// when the one stuck the longest is in it.
	OldestOpen(ctx context.Context) (map[domain.Status]time.Time, error)
}

// Tx is the orders inside one transaction, the one of the reply being consumed.
type Tx interface {
	// Update locks the order, applies the change and keeps it with the events
	// that the change causes. It returns domain.ErrNotFound when there is no
	// such order.
	Update(ctx context.Context, id uuid.UUID, change domain.Change) (*domain.Order, error)
}

// Catalog answers for the menu of a restaurant.
type Catalog interface {
	// Lookup returns the restaurant with only the requested items, all
	// available, or one of the menu errors of the domain.
	Lookup(ctx context.Context, restaurantID string, itemIDs []string) (domain.Restaurant, error)
}
