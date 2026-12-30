// Package app has the use cases of the Order service.
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/catalog"
)

// ErrKeyReused means that the idempotency key belongs to a different request.
var ErrKeyReused = errors.New("idempotency key was used with a different request")

// Catalog answers for the menu of a restaurant.
type Catalog interface {
	Lookup(ctx context.Context, restaurantID string, itemIDs []string) (catalog.Restaurant, error)
}

// Orders is what the use cases of a customer need from storage. Writes keep the
// order and the events it causes together.
type Orders interface {
	Create(ctx context.Context, o *order.Order, request order.Request, events []order.Event) error
	Get(ctx context.Context, id uuid.UUID) (*order.Order, error)
	FindByKey(ctx context.Context, customerID, key string) (*order.Order, []byte, error)
	Update(ctx context.Context, id uuid.UUID, change order.Change) (*order.Order, error)
}

// Service runs the use cases requested by a customer.
type Service struct {
	store    Orders
	catalog  Catalog
	timeouts order.Timeouts
	newID    func() uuid.UUID
	now      func() time.Time
}

// NewService receives the clock and the generator of order IDs.
func NewService(store Orders, menu Catalog, timeouts order.Timeouts, newID func() uuid.UUID, now func() time.Time) *Service {
	return &Service{store: store, catalog: menu, timeouts: timeouts, newID: newID, now: now}
}

// CreateOrder is what a customer chooses. It has no prices on purpose.
type CreateOrder struct {
	RestaurantID string
	Items        []ItemChoice
	Dropoff      order.Address
}

// ItemChoice is an entry of the menu and how many of it.
type ItemChoice struct {
	MenuItemID string
	Quantity   int
}

// hash identifies the content of the request, whatever its JSON looked like.
func (c CreateOrder) hash() ([]byte, error) {
	content, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("hash request: %w", err)
	}
	sum := sha256.Sum256(content)
	return sum[:], nil
}

// Create places an order. Repeating the request with the same key returns the
// order that already exists, even if the menu has changed since.
func (s *Service) Create(ctx context.Context, customerID, key string, command CreateOrder) (*order.Order, error) {
	hash, err := command.hash()
	if err != nil {
		return nil, err
	}
	existing, err := s.find(ctx, customerID, key, hash)
	if !errors.Is(err, order.ErrNotFound) {
		return existing, err
	}

	draft, err := s.draft(ctx, customerID, command)
	if err != nil {
		return nil, err
	}
	created, events, err := order.New(draft, s.timeouts, timestamp(s.now))
	if err != nil {
		return nil, err
	}
	err = s.store.Create(ctx, created, order.Request{IdempotencyKey: key, Hash: hash}, events)
	if errors.Is(err, order.ErrDuplicateKey) {
		return s.find(ctx, customerID, key, hash) // lost to a concurrent request
	}
	if err != nil {
		return nil, err
	}
	observe(created)
	slog.InfoContext(ctx, "order created", "order_id", created.ID, "total_cents", created.TotalCents)
	return created, nil
}

// Get hides the orders of other customers behind order.ErrNotFound.
func (s *Service) Get(ctx context.Context, customerID string, id uuid.UUID) (*order.Order, error) {
	found, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if found.CustomerID != customerID {
		return nil, order.ErrNotFound
	}
	return found, nil
}

// Cancel cancels an order of the customer.
func (s *Service) Cancel(ctx context.Context, customerID string, id uuid.UUID) (*order.Order, error) {
	cancelled, err := s.store.Update(ctx, id, func(o *order.Order) ([]order.Event, error) {
		if o.CustomerID != customerID {
			return nil, order.ErrNotFound
		}
		return o.CancelByCustomer(timestamp(s.now))
	})
	if err != nil {
		return nil, err
	}
	observe(cancelled)
	slog.InfoContext(ctx, "order cancelled by the customer", "order_id", id, "status", cancelled.Status)
	return cancelled, nil
}

func (s *Service) find(ctx context.Context, customerID, key string, hash []byte) (*order.Order, error) {
	existing, existingHash, err := s.store.FindByKey(ctx, customerID, key)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(hash, existingHash) {
		return nil, ErrKeyReused
	}
	return existing, nil
}

func (s *Service) draft(ctx context.Context, customerID string, command CreateOrder) (order.Draft, error) {
	ids := make([]string, len(command.Items))
	for i, item := range command.Items {
		ids[i] = item.MenuItemID
	}
	restaurant, err := s.catalog.Lookup(ctx, command.RestaurantID, ids)
	if err != nil {
		return order.Draft{}, fmt.Errorf("look up the menu: %w", err)
	}
	items := make([]order.Item, len(command.Items))
	for i, choice := range command.Items {
		item := restaurant.Items[choice.MenuItemID]
		items[i] = order.Item{
			MenuItemID:     choice.MenuItemID,
			Name:           item.Name,
			Quantity:       choice.Quantity,
			UnitPriceCents: item.PriceCents,
		}
	}
	return order.Draft{
		ID:           s.newID(),
		CustomerID:   customerID,
		RestaurantID: command.RestaurantID,
		Pickup:       restaurant.Location,
		Dropoff:      command.Dropoff,
		Items:        items,
	}, nil
}

// timestamp has the precision of Postgres, so a stored order reads back equal.
func timestamp(now func() time.Time) time.Time {
	return now().UTC().Truncate(time.Microsecond)
}
