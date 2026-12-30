package pg_test

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/order/adapters/pg"
	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

var now = time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

func setup(t *testing.T) (*pg.Store, *pgxpool.Pool) {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pg.NewStore(pool, uuid.New), pool
}

func newOrder(t *testing.T) (*domain.Order, []domain.Event) {
	t.Helper()
	o, events, err := domain.New(domain.Draft{
		ID:           uuid.New(),
		CustomerID:   "customer-1",
		RestaurantID: "restaurant-1",
		Pickup:       domain.Location{Latitude: 1, Longitude: 2},
		Dropoff:      domain.Address{Text: "Rua Augusta, 100", Location: domain.Location{Latitude: 3, Longitude: 4}},
		Items: []domain.Item{
			{MenuItemID: "b", Name: "Burger", Quantity: 2, UnitPriceCents: 2590},
			{MenuItemID: "a", Name: "Soda", Quantity: 1, UnitPriceCents: 700},
		},
	}, domain.Timeouts{Payment: time.Minute}, now)
	if err != nil {
		t.Fatal(err)
	}
	return o, events
}

var request = domain.Request{IdempotencyKey: "k", Hash: []byte("hash")}

func count(t *testing.T, pool *pgxpool.Pool, table string) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateAndRead(t *testing.T) {
	store, pool := setup(t)
	o, events := newOrder(t)
	if err := store.Create(t.Context(), o, request, events); err != nil {
		t.Fatal(err)
	}

	got, err := store.Get(t.Context(), o.ID)
	if err != nil || !reflect.DeepEqual(got, o) {
		t.Fatalf("got %+v, %v, want %+v", got, err, o)
	}
	got, hash, err := store.FindByKey(t.Context(), o.CustomerID, "k")
	if err != nil || got.ID != o.ID || string(hash) != "hash" {
		t.Fatalf("got %+v, %q, %v", got, hash, err)
	}
	if n := count(t, pool, "outbox"); n != 2 {
		t.Fatalf("got %d events, want 2", n)
	}
}

func TestOrderIsNotStoredWithoutItsEvents(t *testing.T) {
	store, pool := setup(t)
	if _, err := pool.Exec(t.Context(), "ALTER TABLE outbox ADD CHECK (topic <> 'orders')"); err != nil {
		t.Fatal(err)
	}
	o, events := newOrder(t)
	if err := store.Create(t.Context(), o, request, events); err == nil {
		t.Fatal("the outbox failure was ignored")
	}
	if n := count(t, pool, "orders"); n != 0 {
		t.Fatalf("got %d orders without events", n)
	}
}

func TestEventsAreNotStoredWithoutTheirOrder(t *testing.T) {
	store, pool := setup(t)
	// Checked only at commit, after the events were written.
	_, err := pool.Exec(t.Context(), `
		CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused'; END $$;
		CREATE CONSTRAINT TRIGGER refuse AFTER INSERT ON orders
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse()`)
	if err != nil {
		t.Fatal(err)
	}
	o, events := newOrder(t)
	if err := store.Create(t.Context(), o, request, events); err == nil {
		t.Fatal("the order failure was ignored")
	}
	if n := count(t, pool, "outbox"); n != 0 {
		t.Fatalf("got %d events without an order", n)
	}
}

func TestConcurrentCreateWithTheSameKey(t *testing.T) {
	store, pool := setup(t)
	const attempts = 8
	results := make(chan error, attempts)
	var wg sync.WaitGroup
	for range attempts {
		o, events := newOrder(t)
		wg.Go(func() { results <- store.Create(t.Context(), o, request, events) })
	}
	wg.Wait()
	close(results)

	created := 0
	for err := range results {
		if err == nil {
			created++
		} else if !errors.Is(err, domain.ErrDuplicateKey) {
			t.Error(err)
		}
	}
	if created != 1 || count(t, pool, "orders") != 1 || count(t, pool, "outbox") != 2 {
		t.Fatalf("%d attempts created an order", created)
	}
}

func TestUpdate(t *testing.T) {
	store, pool := setup(t)
	o, events := newOrder(t)
	if err := store.Create(t.Context(), o, request, events); err != nil {
		t.Fatal(err)
	}
	cancel := func(o *domain.Order) ([]domain.Event, error) { return o.CancelByCustomer(now.Add(time.Minute)) }

	updated, err := store.Update(t.Context(), o.ID, cancel)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(t.Context(), o.ID)
	if err != nil || stored.Status != domain.StatusCancelled || !reflect.DeepEqual(stored, updated) {
		t.Fatalf("got %+v, %v, want %+v", stored, err, updated)
	}

	if _, err := store.Update(t.Context(), o.ID, cancel); !errors.Is(err, domain.ErrNotCancellable) {
		t.Fatalf("got %v, want ErrNotCancellable", err)
	}
	if n := count(t, pool, "outbox"); n != 3 {
		t.Fatalf("got %d events, want 3", n)
	}
}

func TestUnknownOrder(t *testing.T) {
	store, _ := setup(t)
	if _, err := store.Get(t.Context(), uuid.New()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Get: %v", err)
	}
	if _, _, err := store.FindByKey(t.Context(), "customer-1", "k"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindByKey: %v", err)
	}
	if _, err := store.Update(t.Context(), uuid.New(), nil); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update: %v", err)
	}
}
