package domain_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

func TestInvalidFieldsAreRefused(t *testing.T) {
	place := domain.Restaurant{ID: "burger-house", Name: "Burger House", Location: domain.Location{Latitude: -23.5, Longitude: -46.6}}
	item := domain.Item{ID: "soda", Name: "Soda", PriceCents: 700}
	if err := errors.Join(place.Validate(), item.Validate()); err != nil {
		t.Fatal(err)
	}
	restaurants := map[string]func(*domain.Restaurant){
		"restaurant_id": func(r *domain.Restaurant) { r.ID = "Burger_House" },
		"name":          func(r *domain.Restaurant) { r.Name = "  " },
		"latitude":      func(r *domain.Restaurant) { r.Location.Latitude = 90.1 },
		"longitude":     func(r *domain.Restaurant) { r.Location.Longitude = math.NaN() },
	}
	for field, spoil := range restaurants {
		bad := place
		spoil(&bad)
		assertInvalid(t, bad.Validate(), field)
	}
	items := []struct {
		field string
		spoil func(*domain.Item)
	}{
		{"menu_item_id", func(i *domain.Item) { i.ID = "" }},
		{"menu_item_id", func(i *domain.Item) { i.ID = strings.Repeat("a", 65) }},
		{"name", func(i *domain.Item) { i.Name = strings.Repeat("a", 201) }},
		{"name", func(i *domain.Item) { i.Name = "nul\x00" }}, // Postgres cannot store it
		{"price_cents", func(i *domain.Item) { i.PriceCents = 0 }},
		{"price_cents", func(i *domain.Item) { i.PriceCents = -1 }},
		{"price_cents", func(i *domain.Item) { i.PriceCents = domain.MaxPriceCents + 1 }},
	}
	for _, c := range items {
		bad := item
		c.spoil(&bad)
		assertInvalid(t, bad.Validate(), c.field)
	}
	item.PriceCents = domain.MaxPriceCents
	if err := item.Validate(); err != nil {
		t.Fatalf("the highest price was refused: %v", err)
	}
}

func assertInvalid(t *testing.T, err error, field string) {
	t.Helper()
	var invalid *domain.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != field {
		t.Errorf("got %v, want an invalid %s", err, field)
	}
}
