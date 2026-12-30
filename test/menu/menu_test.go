// Package menu_test keeps the demonstration menu of the Restaurant service
// equal to the one the tests of Order and the load test count on. No service
// imports another, so the comparison lives here.
package menu_test

import (
	"testing"

	"github.com/samuka7abr/larica/internal/order/adapters/memory"
	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
)

func TestDemoMenuIsTheCatalogOfOrder(t *testing.T) {
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	store := pg.NewStore(pool)
	restaurants, err := store.Restaurants(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := memory.Default()
	if len(restaurants) != len(want) {
		t.Fatalf("got %d restaurants, want %d", len(restaurants), len(want))
	}
	for id, expected := range want {
		got, err := store.Menu(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Location.Latitude != expected.Location.Latitude || got.Location.Longitude != expected.Location.Longitude {
			t.Errorf("%s is at %+v, want %+v", id, got.Location, expected.Location)
		}
		if len(got.Items) != len(expected.Items) {
			t.Errorf("%s has %d items, want %d", id, len(got.Items), len(expected.Items))
		}
		for _, item := range got.Items {
			if had := (domain.MenuItem{Name: item.Name, PriceCents: item.PriceCents, Available: item.Available}); had != expected.Items[item.ID] {
				t.Errorf("%s/%s is %+v, want %+v", id, item.ID, had, expected.Items[item.ID])
			}
		}
	}
}
