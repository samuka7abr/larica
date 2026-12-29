// Package app has the use cases of the Restaurant service.
package app

import (
	"context"
	"log/slog"

	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

// Menu reads and changes what the restaurants sell.
type Menu struct {
	store *postgres.Store
}

// NewMenu uses the given storage.
func NewMenu(store *postgres.Store) *Menu { return &Menu{store: store} }

// Restaurants returns all of them.
func (m *Menu) Restaurants(ctx context.Context) ([]restaurant.Restaurant, error) {
	return m.store.Restaurants(ctx)
}

// Get returns a restaurant with all its items, available or not.
func (m *Menu) Get(ctx context.Context, restaurantID string) (restaurant.Menu, error) {
	// An ID that cannot be saved is not looked up.
	if !restaurant.ValidID(restaurantID) {
		return restaurant.Menu{}, restaurant.ErrNotFound
	}
	return m.store.Menu(ctx, restaurantID)
}

// SaveRestaurant registers the restaurant or changes it. The caller has to be
// that restaurant.
func (m *Menu) SaveRestaurant(ctx context.Context, r restaurant.Restaurant) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := m.store.SaveRestaurant(ctx, r); err != nil {
		return err
	}
	slog.InfoContext(ctx, "restaurant saved", "restaurant_id", r.ID)
	return nil
}

// SaveItem adds or changes an item. Orders already created keep their price.
func (m *Menu) SaveItem(ctx context.Context, restaurantID string, item restaurant.Item) error {
	if err := item.Validate(); err != nil {
		return err
	}
	if err := m.store.SaveItem(ctx, restaurantID, item); err != nil {
		return err
	}
	slog.InfoContext(ctx, "menu item saved", "restaurant_id", restaurantID, "menu_item_id", item.ID,
		"price_cents", item.PriceCents, "available", item.Available)
	return nil
}
