package app_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/catalog"
	"github.com/samuka7abr/larica/internal/order/postgres"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

type fixture struct {
	t      *testing.T
	pool   *pgxpool.Pool
	orders *app.Service
	saga   *app.Saga
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: testenv.Pool(t, testenv.Database(t))}
	if err := postgres.Migrate(t.Context(), f.pool); err != nil {
		t.Fatal(err)
	}
	store := postgres.NewStore(f.pool, uuid.New)
	f.orders = app.NewService(store, catalog.Default(), uuid.New, time.Now)
	f.saga = app.NewSaga(store, order.Timeouts{Restaurant: time.Minute}, time.Now)
	return f
}

func (f *fixture) create() uuid.UUID {
	f.t.Helper()
	created, err := f.orders.Create(f.t.Context(), "alice", uuid.NewString(), app.CreateOrder{
		RestaurantID: "burger-house",
		Items:        []app.ItemChoice{{MenuItemID: "soda", Quantity: 1}},
		Dropoff:      order.Address{Text: "Rua Augusta, 100"},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return created.ID
}

func (f *fixture) apply(id uuid.UUID, reply order.Reply) error {
	return pgx.BeginFunc(f.t.Context(), f.pool, func(tx pgx.Tx) error {
		return f.saga.Apply(f.t.Context(), tx, id, reply)
	})
}

func (f *fixture) assertStatus(id uuid.UUID, want order.Status) {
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
	if err := f.apply(id, order.PaymentApproved{PaymentID: "p"}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, order.StatusAwaitingRestaurant)
	if n := f.events(); n != 4 { // two for each step
		t.Fatalf("got %d events", n)
	}
	if err := f.apply(id, order.RestaurantRejected{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, order.StatusRefunding)
}

func TestUnexpectedReplyIsNotAFailure(t *testing.T) {
	f := newFixture(t)
	id := f.create()
	if err := f.apply(id, order.OrderDelivered{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, order.StatusPendingPayment)
	if n := f.events(); n != 2 {
		t.Fatalf("got %d events", n)
	}
}

func TestReplyToAnUnknownOrderIsInvalid(t *testing.T) {
	f := newFixture(t)
	if err := f.apply(uuid.New(), order.PaymentDeclined{}); !errors.Is(err, consumer.ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}
