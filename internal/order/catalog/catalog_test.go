package catalog_test

import (
	"errors"
	"testing"

	"github.com/samuka7abr/larica/internal/order/catalog"
)

func TestLookup(t *testing.T) {
	menu := catalog.Default()

	restaurant, err := menu.Lookup(t.Context(), "burger-house", []string{"soda", "classic-burger", "soda"})
	if err != nil {
		t.Fatal(err)
	}
	if len(restaurant.Items) != 2 || restaurant.Items["soda"].PriceCents != 700 {
		t.Fatalf("got %+v", restaurant.Items)
	}

	tests := map[string]struct {
		restaurant, item string
		want             error
	}{
		"unknown restaurant":         {"nowhere", "soda", catalog.ErrUnknownRestaurant},
		"unknown item":               {"burger-house", "sushi", catalog.ErrUnknownItem},
		"item of another restaurant": {"burger-house", "margherita", catalog.ErrUnknownItem},
		"unavailable item":           {"burger-house", "milkshake", catalog.ErrItemUnavailable},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := menu.Lookup(t.Context(), tt.restaurant, []string{tt.item})
			if !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}
