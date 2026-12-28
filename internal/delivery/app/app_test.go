package app_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/postgres"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

const (
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	parent  = "00-" + traceID + "-00f067aa0ba902b7-01"
)

var timeouts = delivery.Timeouts{Search: 2 * time.Minute, Pickup: 15 * time.Minute}

type fixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	service *app.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, pool: pool, service: app.NewService(pool, timeouts, uuid.New, time.Now)}
}

func (f *fixture) request(orderID uuid.UUID) error {
	return pgx.BeginFunc(f.t.Context(), f.pool, func(tx pgx.Tx) error {
		return f.service.Request(f.t.Context(), tx, delivery.Request{
			OrderID:     orderID,
			Pickup:      delivery.Location{Latitude: 1, Longitude: 2},
			Dropoff:     delivery.Address{Text: "Rua Augusta, 100", Location: delivery.Location{Latitude: 3, Longitude: 4}},
			RequestedAt: time.Now(),
			Trace:       delivery.Trace{Parent: parent},
		})
	})
}

func (f *fixture) cancel(orderID uuid.UUID) error {
	return pgx.BeginFunc(f.t.Context(), f.pool, func(tx pgx.Tx) error { return f.service.Cancel(f.t.Context(), tx, orderID) })
}

// create returns the delivery of a new order.
func (f *fixture) create() delivery.Delivery {
	f.t.Helper()
	orderID := uuid.New()
	if err := f.request(orderID); err != nil {
		f.t.Fatal(err)
	}
	return f.byOrder(orderID)
}

func (f *fixture) byOrder(orderID uuid.UUID) (d delivery.Delivery) {
	f.t.Helper()
	err := pgx.BeginFunc(f.t.Context(), f.pool, func(tx pgx.Tx) (err error) {
		d, err = postgres.LockByOrder(f.t.Context(), tx, orderID)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *fixture) assign(d delivery.Delivery, driver string) {
	f.t.Helper()
	if err := f.service.Assign(f.t.Context(), d.ID, driver); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) assertStatus(orderID uuid.UUID, want delivery.Status) {
	f.t.Helper()
	if got := f.byOrder(orderID).Status; got != want {
		f.t.Fatalf("delivery is %s, want %s", got, want)
	}
}

// published returns the events of an order in the outbox.
func (f *fixture) published(orderID uuid.UUID) (all []*deliveriesv1.DeliveryEvent) {
	f.t.Helper()
	rows, err := f.pool.Query(f.t.Context(), "SELECT payload FROM outbox WHERE key = $1 ORDER BY id", orderID.String())
	if err != nil {
		f.t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		f.t.Fatal(err)
	}
	for _, payload := range payloads {
		event := &deliveriesv1.DeliveryEvent{}
		if err := proto.Unmarshal(payload, event); err != nil {
			f.t.Fatal(err)
		}
		all = append(all, event)
	}
	return all
}

func (f *fixture) assertTypes(orderID uuid.UUID, want ...string) {
	f.t.Helper()
	var got []string
	for _, event := range f.published(orderID) {
		got = append(got, event.GetMetadata().GetType())
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("published %v, want %v", got, want)
	}
}

// together runs the attempts at the same time and returns their errors.
func together(n int, attempt func(i int) error) []error {
	results := make([]error, n)
	start := make(chan struct{})
	var attempts sync.WaitGroup
	for i := range n {
		attempts.Go(func() { <-start; results[i] = attempt(i) })
	}
	close(start)
	attempts.Wait()
	return results
}

func assertOneWins(t *testing.T, results []error, others error) {
	t.Helper()
	won := 0
	for _, err := range results {
		if err == nil {
			won++
		} else if !errors.Is(err, others) {
			t.Errorf("got %v, want %v", err, others)
		}
	}
	if won != 1 {
		t.Errorf("%d attempts won, want 1", won)
	}
}

func TestDeliveryIsStoredAsRequested(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.create()
	if d.Status != delivery.StatusSearching || d.Deadline.Sub(d.RequestedAt) != timeouts.Search || d.NextAttempt.IsZero() ||
		d.Pickup.Longitude != 2 || d.Dropoff.Location.Latitude != 3 || d.Dropoff.Text == "" || d.Trace.Parent != parent {
		t.Fatalf("got %+v", d)
	}
}

func TestDriverGetsOneOfTheDeliveries(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	deliveries := []delivery.Delivery{f.create(), f.create(), f.create(), f.create()}
	results := together(len(deliveries), func(i int) error { return f.service.Assign(t.Context(), deliveries[i].ID, "ana") })
	assertOneWins(t, results, delivery.ErrDriverUnavailable)
	for i, err := range results {
		if err == nil {
			f.assertStatus(deliveries[i].OrderID, delivery.StatusAssigned)
			f.assertTypes(deliveries[i].OrderID, "delivery.assigned")
		} else {
			f.assertStatus(deliveries[i].OrderID, delivery.StatusSearching)
			f.assertTypes(deliveries[i].OrderID)
		}
	}
}

func TestDeliveryGetsOneOfTheDrivers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.create()
	results := together(4, func(i int) error { return f.service.Assign(t.Context(), d.ID, fmt.Sprint("driver-", i)) })
	assertOneWins(t, results, delivery.ErrWrongStatus)
	f.assertTypes(d.OrderID, "delivery.assigned")

	// Those who lost are still free.
	for i, err := range results {
		if err != nil {
			f.assign(f.create(), fmt.Sprint("driver-", i))
		}
	}
}

func TestCancellationFreesTheDriver(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.create()
	f.assign(d, "ana")
	for range 2 { // refunding, then cancelled
		if err := f.cancel(d.OrderID); err != nil {
			t.Fatal(err)
		}
	}
	f.assertStatus(d.OrderID, delivery.StatusCancelled)
	f.assertTypes(d.OrderID, "delivery.assigned")
	f.assign(f.create(), "ana")

	if err := f.service.Assign(t.Context(), d.ID, "bia"); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("assigned a cancelled delivery: %v", err)
	}
}

func TestEventsBelongToTheTraceOfTheOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.create()
	// The loop that assigns has no trace.
	f.assign(d, "ana")
	for _, event := range f.published(d.OrderID) {
		if got := event.GetMetadata().GetTraceparent(); !strings.Contains(got, traceID) {
			t.Errorf("%s has traceparent %q", event.GetMetadata().GetType(), got)
		}
	}
}

// The stub has been running on the same database that the service will use.
func TestDatabaseOfTheStubIsMigrated(t *testing.T) {
	t.Parallel()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := worker.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	orderID := uuid.New()
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		return outbox.Write(t.Context(), tx, outbox.Message{EventID: uuid.New(), Topic: "deliveries", Key: orderID.String(), Payload: []byte{}})
	})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 { // every instance does it
		if err := postgres.Migrate(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{t: t, pool: pool, service: app.NewService(pool, timeouts, uuid.New, time.Now)}
	if n := len(f.published(orderID)); n != 1 {
		t.Errorf("%d events left in the outbox, want 1", n)
	}
	if err := f.cancel(orderID); err != nil {
		t.Errorf("cancel an order that the stub handled: %v", err)
	}
	f.assign(f.create(), "ana")
}
