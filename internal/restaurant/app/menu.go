// Package app has the use cases of the Restaurant service.
package app

import (
	"context"
	"log/slog"
	"slices"

	"github.com/samuka7abr/larica/internal/restaurant"
)

// MenuStore is what the menus need from the storage.
type MenuStore interface {
	Restaurants(ctx context.Context) ([]restaurant.Restaurant, error)
	Menu(ctx context.Context, restaurantID string) (restaurant.Menu, error)
	Quote(ctx context.Context, restaurantID string, itemIDs []string) (restaurant.Menu, error)
	SaveRestaurant(ctx context.Context, r restaurant.Restaurant) error
	SaveItem(ctx context.Context, restaurantID string, item restaurant.Item) error
}

// Menu reads and changes what the restaurants sell.
type Menu struct {
	store MenuStore
}

// NewMenu uses the given storage.
func NewMenu(store MenuStore) *Menu { return &Menu{store: store} }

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

// Quote returns a restaurant with only those of the items that exist, available
// or not.
func (m *Menu) Quote(ctx context.Context, restaurantID string, itemIDs []string) (restaurant.Menu, error) {
	if !restaurant.ValidID(restaurantID) {
		return restaurant.Menu{}, restaurant.ErrNotFound
	}
	// Nor is an item looked up by such an ID: Postgres refuses some of them.
	known := slices.DeleteFunc(slices.Clone(itemIDs), func(id string) bool { return !restaurant.ValidID(id) })
	return m.store.Quote(ctx, restaurantID, known)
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
