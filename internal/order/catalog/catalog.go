// Package catalog has the names, prices and availability of a menu. Order asks
// the Restaurant service; the menu in memory is for the tests.
package catalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/samuka7abr/larica/internal/order"
)

// Reasons for refusing a lookup.
var (
	ErrUnknownRestaurant = errors.New("unknown restaurant")
	ErrUnknownItem       = errors.New("unknown menu item")
	ErrItemUnavailable   = errors.New("menu item is unavailable")
	// ErrUnavailable means that the menu cannot be read now.
	ErrUnavailable = errors.New("menu cannot be read")
)

// Item is an entry of the menu.
type Item struct {
	Name       string
	PriceCents int64
	Available  bool
}

// Restaurant has the items by ID.
type Restaurant struct {
	Location order.Location
	Items    map[string]Item
}

// Memory is a catalog by restaurant ID.
type Memory map[string]Restaurant

// Lookup returns the restaurant with only the requested items, all available.
func (m Memory) Lookup(_ context.Context, restaurantID string, itemIDs []string) (Restaurant, error) {
	restaurant, ok := m[restaurantID]
	if !ok {
		return Restaurant{}, fmt.Errorf("%w: %q", ErrUnknownRestaurant, restaurantID)
	}
	items := make(map[string]Item, len(itemIDs))
	for _, id := range itemIDs {
		item, ok := restaurant.Items[id]
		if !ok {
			return Restaurant{}, fmt.Errorf("%w: %q", ErrUnknownItem, id)
		}
		if !item.Available {
			return Restaurant{}, fmt.Errorf("%w: %q", ErrItemUnavailable, id)
		}
		items[id] = item
	}
	return Restaurant{Location: restaurant.Location, Items: items}, nil
}

// Default is the demonstration menu, the same that Restaurant starts with.
func Default() Memory {
	return Memory{
		"burger-house": {
			Location: order.Location{Latitude: -23.5614, Longitude: -46.6559},
			Items: map[string]Item{
				"classic-burger": {Name: "Classic burger", PriceCents: 2590, Available: true},
				"fries":          {Name: "French fries", PriceCents: 1290, Available: true},
				"soda":           {Name: "Soda", PriceCents: 700, Available: true},
				"milkshake":      {Name: "Milkshake", PriceCents: 1890, Available: false},
			},
		},
		"pizza-place": {
			Location: order.Location{Latitude: -23.5505, Longitude: -46.6333},
			Items: map[string]Item{
				"margherita": {Name: "Margherita pizza", PriceCents: 4990, Available: true},
				"soda":       {Name: "Soda", PriceCents: 800, Available: true},
			},
		},
	}
}
