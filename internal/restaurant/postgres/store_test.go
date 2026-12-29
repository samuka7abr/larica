package postgres_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/platform/worker"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

func setup(t *testing.T) (*postgres.Store, *pgxpool.Pool) {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return postgres.NewStore(pool), pool
}

var (
	place = restaurant.Restaurant{ID: "taco-bar", Name: "Taco Bar", Location: restaurant.Location{Latitude: 1, Longitude: 2}}
	taco  = restaurant.Item{ID: "taco", Name: "Taco", PriceCents: 900, Available: true}
)

func TestSavedChangesAreRead(t *testing.T) {
	store, _ := setup(t)
	if err := store.SaveRestaurant(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveItem(t.Context(), place.ID, taco); err != nil {
		t.Fatal(err)
	}
	renamed, dearer := place, taco
	renamed.Name, renamed.Location.Latitude = "Taco Club", 3
	dearer.Name, dearer.PriceCents, dearer.Available = "Big taco", 1100, false
	if err := store.SaveRestaurant(t.Context(), renamed); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveItem(t.Context(), place.ID, dearer); err != nil {
		t.Fatal(err)
	}

	got, err := store.Menu(t.Context(), place.ID)
	want := restaurant.Menu{Restaurant: renamed, Items: []restaurant.Item{dearer}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
	all, err := store.Restaurants(t.Context())
	if err != nil || len(all) != 3 || all[2] != renamed {
		t.Fatalf("got %+v, %v", all, err)
	}
}

func TestUnknownRestaurantHasNoMenuAndNoItems(t *testing.T) {
	store, _ := setup(t)
	if _, err := store.Menu(t.Context(), place.ID); !errors.Is(err, restaurant.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if err := store.SaveItem(t.Context(), place.ID, taco); !errors.Is(err, restaurant.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestMigratingAgainKeepsTheMenuAsItWas(t *testing.T) {
	store, pool := setup(t)
	before, err := store.Menu(t.Context(), "burger-house")
	if err != nil {
		t.Fatal(err)
	}
	changed := before.Items[0]
	changed.PriceCents++
	if err := store.SaveItem(t.Context(), before.ID, changed); err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	after, err := store.Menu(t.Context(), "burger-house")
	if err != nil || len(after.Items) != len(before.Items) || after.Items[0] != changed {
		t.Fatalf("got %+v, %v", after, err)
	}
}

// The stub already runs on this database until the service replaces it.
func TestMigratesTheDatabaseOfTheStub(t *testing.T) {
	pool := testenv.Pool(t, testenv.Database(t))
	if err := worker.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
}
