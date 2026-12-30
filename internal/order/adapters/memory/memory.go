// Package memory is a catalog of menus kept in memory, for the tests. The
// service asks the Restaurant service instead.
package memory

import (
	"context"
	"fmt"

	"github.com/samuka7abr/larica/internal/order/domain"
)

// Catalog has the restaurants by ID.
type Catalog map[string]domain.Restaurant

// Lookup returns the restaurant with only the requested items, all available.
func (c Catalog) Lookup(_ context.Context, restaurantID string, itemIDs []string) (domain.Restaurant, error) {
	restaurant, ok := c[restaurantID]
	if !ok {
		return domain.Restaurant{}, fmt.Errorf("%w: %q", domain.ErrUnknownRestaurant, restaurantID)
	}
	items := make(map[string]domain.MenuItem, len(itemIDs))
	for _, id := range itemIDs {
		item, ok := restaurant.Items[id]
		if !ok {
			return domain.Restaurant{}, fmt.Errorf("%w: %q", domain.ErrUnknownItem, id)
		}
		if !item.Available {
			return domain.Restaurant{}, fmt.Errorf("%w: %q", domain.ErrItemUnavailable, id)
		}
		items[id] = item
	}
	return domain.Restaurant{Location: restaurant.Location, Items: items}, nil
}

// Default is the demonstration menu, the same that Restaurant starts with.
func Default() Catalog {
	return Catalog{
		"burger-house": {
			Location: domain.Location{Latitude: -23.5614, Longitude: -46.6559},
			Items: map[string]domain.MenuItem{
				"classic-burger": {Name: "Classic burger", PriceCents: 2590, Available: true},
				"fries":          {Name: "French fries", PriceCents: 1290, Available: true},
				"soda":           {Name: "Soda", PriceCents: 700, Available: true},
				"milkshake":      {Name: "Milkshake", PriceCents: 1890, Available: false},
			},
		},
		"pizza-place": {
			Location: domain.Location{Latitude: -23.5505, Longitude: -46.6333},
			Items: map[string]domain.MenuItem{
				"margherita": {Name: "Margherita pizza", PriceCents: 4990, Available: true},
				"soda":       {Name: "Soda", PriceCents: 800, Available: true},
			},
		},
	}
}
