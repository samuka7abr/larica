package app_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/app"
)

func BenchmarkCreate(b *testing.B) {
	f := newFixture(b)
	command := app.CreateOrder{
		RestaurantID: "burger-house",
		Items:        []app.ItemChoice{{MenuItemID: "classic-burger", Quantity: 1}, {MenuItemID: "soda", Quantity: 2}},
		Dropoff:      order.Address{Text: "Rua Augusta, 100"},
	}
	for b.Loop() {
		if _, err := f.orders.Create(b.Context(), "alice", uuid.NewString(), command); err != nil {
			b.Fatal(err)
		}
	}
}
