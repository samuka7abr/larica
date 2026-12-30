package app_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/order/adapters/memory"
	"github.com/samuka7abr/larica/internal/order/adapters/pg"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

type fixture struct {
	t      testing.TB
	pool   *pgxpool.Pool
	orders *app.Service
	saga   *app.Saga
	store  *pg.Store
	clock  *clock
}

// clock moves only when the test says so.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

var timeouts = domain.Timeouts{Payment: 2 * time.Minute, Restaurant: 5 * time.Minute, Delivery: 10 * time.Minute}

func newFixture(t testing.TB) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: testenv.Pool(t, testenv.Database(t)), clock: &clock{now: time.Now()}}
	if err := pg.Migrate(t.Context(), f.pool); err != nil {
		t.Fatal(err)
	}
	f.restart()
	return f
}

// restart forgets everything that is not in the database.
func (f *fixture) restart() {
	store := pg.NewStore(f.pool, uuid.New)
	f.store = store
	f.orders = app.NewService(store, memory.Default(), timeouts, uuid.New, f.clock.Now)
	f.saga = app.NewSaga(store, timeouts, f.clock.Now)
}

func (f *fixture) create() uuid.UUID {
	f.t.Helper()
	created, err := f.orders.Create(f.t.Context(), "alice", uuid.NewString(), app.CreateOrder{
		RestaurantID: "burger-house",
		Items:        []app.ItemChoice{{MenuItemID: "soda", Quantity: 1}},
		Dropoff:      domain.Address{Text: "Rua Augusta, 100"},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return created.ID
}

func (f *fixture) apply(id uuid.UUID, reply domain.Reply) error {
	return pgx.BeginFunc(f.t.Context(), f.pool, func(tx pgx.Tx) error {
		return f.saga.Apply(f.t.Context(), f.store.In(tx), id, reply)
	})
}

func (f *fixture) assertStatus(id uuid.UUID, want domain.Status) {
	f.t.Helper()
	o, err := f.orders.Get(f.t.Context(), "alice", id)
	if err != nil {
		f.t.Fatal(err)
	}
	if o.Status != want {
		f.t.Fatalf("order is %s, want %s", o.Status, want)
	}
}

func (f *fixture) events() (n int) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.t.Context(), "SELECT count(*) FROM outbox").Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestRepliesAreStoredWithTheirEvents(t *testing.T) {
	f := newFixture(t)
	id := f.create()
	if err := f.apply(id, domain.PaymentApproved{PaymentID: "p"}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusAwaitingRestaurant)
	if n := f.events(); n != 4 { // two for each step
		t.Fatalf("got %d events", n)
	}
	if err := f.apply(id, domain.RestaurantRejected{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusRefunding)
}

func TestUnexpectedReplyIsNotAFailure(t *testing.T) {
	f := newFixture(t)
	id := f.create()
	if err := f.apply(id, domain.OrderDelivered{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusPendingPayment)
	if n := f.events(); n != 2 {
		t.Fatalf("got %d events", n)
	}
}

func TestReplyToAnUnknownOrderFails(t *testing.T) {
	f := newFixture(t)
	if err := f.apply(uuid.New(), domain.PaymentDeclined{}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}
