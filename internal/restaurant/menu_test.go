package restaurant_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/restaurant"
)

func TestInvalidFieldsAreRefused(t *testing.T) {
	place := restaurant.Restaurant{ID: "burger-house", Name: "Burger House", Location: restaurant.Location{Latitude: -23.5, Longitude: -46.6}}
	item := restaurant.Item{ID: "soda", Name: "Soda", PriceCents: 700}
	if err := errors.Join(place.Validate(), item.Validate()); err != nil {
		t.Fatal(err)
	}
	restaurants := map[string]func(*restaurant.Restaurant){
		"restaurant_id": func(r *restaurant.Restaurant) { r.ID = "Burger_House" },
		"name":          func(r *restaurant.Restaurant) { r.Name = "  " },
		"latitude":      func(r *restaurant.Restaurant) { r.Location.Latitude = 90.1 },
		"longitude":     func(r *restaurant.Restaurant) { r.Location.Longitude = math.NaN() },
	}
	for field, spoil := range restaurants {
		bad := place
		spoil(&bad)
		assertInvalid(t, bad.Validate(), field)
	}
	items := []struct {
		field string
		spoil func(*restaurant.Item)
	}{
		{"menu_item_id", func(i *restaurant.Item) { i.ID = "" }},
		{"menu_item_id", func(i *restaurant.Item) { i.ID = strings.Repeat("a", 65) }},
		{"name", func(i *restaurant.Item) { i.Name = strings.Repeat("a", 201) }},
		{"name", func(i *restaurant.Item) { i.Name = "nul\x00" }}, // Postgres cannot store it
		{"price_cents", func(i *restaurant.Item) { i.PriceCents = 0 }},
		{"price_cents", func(i *restaurant.Item) { i.PriceCents = -1 }},
		{"price_cents", func(i *restaurant.Item) { i.PriceCents = restaurant.MaxPriceCents + 1 }},
	}
	for _, c := range items {
		bad := item
		c.spoil(&bad)
		assertInvalid(t, bad.Validate(), c.field)
	}
	item.PriceCents = restaurant.MaxPriceCents
	if err := item.Validate(); err != nil {
		t.Fatalf("the highest price was refused: %v", err)
	}
}

func assertInvalid(t *testing.T, err error, field string) {
	t.Helper()
	var invalid *restaurant.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != field {
		t.Errorf("got %v, want an invalid %s", err, field)
	}
}
