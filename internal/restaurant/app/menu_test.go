package app_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

func TestInvalidChangesAreNotStored(t *testing.T) {
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	menu := app.NewMenu(pg.NewStore(pool))
	before, err := menu.Get(t.Context(), "burger-house")
	if err != nil {
		t.Fatal(err)
	}

	unnamed, free := before.Restaurant, before.Items[0]
	unnamed.Name, free.PriceCents = "", 0
	for _, err := range []error{
		menu.SaveRestaurant(t.Context(), unnamed),
		menu.SaveItem(t.Context(), before.ID, free),
	} {
		var invalid *domain.ValidationError
		if !errors.As(err, &invalid) {
			t.Errorf("got %v, want a validation error", err)
		}
	}
	after, err := menu.Get(t.Context(), before.ID)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("got %+v, %v, want %+v", after, err, before)
	}
	if _, err := menu.Get(t.Context(), "No Such ID"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}
