package app_test

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/samuka7abr/larica/internal/order/domain"
)

// prepare creates an order that waits for its driver.
func (f *fixture) prepare() uuid.UUID {
	f.t.Helper()
	id := f.create()
	f.approve(id)
	if err := f.apply(id, domain.RestaurantAccepted{}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) assertRefundedOnce(id uuid.UUID) {
	f.t.Helper()
	o, err := f.orders.Get(f.t.Context(), "alice", id)
	if err != nil {
		f.t.Fatal(err)
	}
	if o.Status != domain.StatusRefunding || o.CancelReason != domain.ReasonNoDriverAvailable {
		f.t.Fatalf("order is %s (%s)", o.Status, o.CancelReason)
	}
	if err := f.apply(id, domain.PaymentRefunded{}); err != nil {
		f.t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusCancelled)
	if n := f.count(id, "payment.refund_requested"); n != 1 {
		f.t.Fatalf("asked for %d refunds, want 1", n)
	}
}

func TestOrderWithoutADriverIsRefunded(t *testing.T) {
	f := newFixture(t)
	id := f.prepare()
	f.restart()

	f.clock.now = f.clock.now.Add(timeouts.Delivery - time.Second)
	f.expire(0)
	f.clock.now = f.clock.now.Add(time.Second)
	f.expire(1)
	f.expire(0)
	f.assertRefundedOnce(id)
}

func TestOrderThatWasPreparingBeforeTheDeadlineExpires(t *testing.T) {
	f := newFixture(t)
	id := f.prepare()

	db := stdlib.OpenDBFromPool(f.pool)
	t.Cleanup(func() { _ = db.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("../adapters/pg/migrations"),
		goose.WithTableName("goose_order"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Orders in flight during the upgrade still get time for their driver.
	f.expire(0)
	f.clock.now = f.clock.now.Add(11 * time.Minute)
	f.expire(1)
	f.assertRefundedOnce(id)
}

func TestAssignmentAndExpirationRace(t *testing.T) {
	f := newFixture(t)
	winners := map[domain.Status]int{}
	for range 30 {
		id := f.prepare()
		f.clock.now = f.clock.now.Add(timeouts.Delivery)

		var assignment, expiration error
		var expired int
		var wg sync.WaitGroup
		wg.Go(func() { assignment = f.apply(id, domain.DriverAssigned{}) })
		wg.Go(func() { expired, expiration = f.saga.ExpireAll(t.Context()) })
		wg.Wait()
		if assignment != nil || expiration != nil {
			t.Fatal(assignment, expiration)
		}

		o, err := f.orders.Get(t.Context(), "alice", id)
		if err != nil {
			t.Fatal(err)
		}
		winners[o.Status]++
		changes, refunds := f.count(id, "order.status_changed"), f.count(id, "payment.refund_requested")
		switch o.Status {
		case domain.StatusDriverAssigned:
			if expired != 0 || changes != 4 || refunds != 0 {
				t.Fatalf("assigned: %d expired, %d changes, %d refunds", expired, changes, refunds)
			}
		case domain.StatusRefunding:
			if expired != 1 || changes != 4 || refunds != 1 {
				t.Fatalf("expired: %d expired, %d changes, %d refunds", expired, changes, refunds)
			}
		default:
			t.Fatalf("order is %s", o.Status)
		}
	}
	t.Logf("winners: %v", winners)
}

// Ignored means no error: the consumer moves on, and nothing goes to the DLQ.
func TestLateDeliveryRepliesAreIgnored(t *testing.T) {
	f := newFixture(t)
	id := f.prepare()
	f.clock.now = f.clock.now.Add(timeouts.Delivery)
	f.expire(1)

	for _, status := range []domain.Status{domain.StatusRefunding, domain.StatusCancelled} {
		if status == domain.StatusCancelled {
			if err := f.apply(id, domain.PaymentRefunded{}); err != nil {
				t.Fatal(err)
			}
		}
		events := f.events()
		for _, reply := range []domain.Reply{
			domain.DriverAssigned{}, domain.OrderPickedUp{}, domain.OrderDelivered{}, domain.NoDriverAvailable{},
		} {
			if err := f.apply(id, reply); err != nil {
				t.Fatalf("%T in %s: %v", reply, status, err)
			}
			f.assertStatus(id, status)
		}
		if n := f.events(); n != events {
			t.Fatalf("%s: %d new events", status, n-events)
		}
	}
}

// ages reads the gauge of the oldest order in each status.
func ages(t *testing.T) map[domain.Status]float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	values := map[domain.Status]float64{}
	for _, family := range families {
		if family.GetName() != "larica_order_oldest_seconds" {
			continue
		}
		for _, metric := range family.GetMetric() {
			values[domain.Status(metric.GetLabel()[0].GetValue())] = metric.GetGauge().GetValue()
		}
	}
	return values
}

func TestAgeOfTheOldestOrderInEachStatus(t *testing.T) {
	f := newFixture(t)
	measure := func(want map[domain.Status]float64) {
		t.Helper()
		if err := f.saga.MeasureAges(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := ages(t)
		for _, status := range domain.Statuses() {
			value, exists := got[status]
			if exists == status.Final() {
				t.Fatalf("series of %s exists: %t", status, exists)
			}
			// The clock of the test is finer than the one of Postgres.
			if value < want[status]-0.001 || value > want[status]+0.001 {
				t.Fatalf("%s: got %v seconds, want %v", status, value, want[status])
			}
		}
	}

	old := f.prepare()
	f.clock.now = f.clock.now.Add(time.Minute)
	f.prepare()
	f.create()
	f.clock.now = f.clock.now.Add(30 * time.Second)
	measure(map[domain.Status]float64{domain.StatusPreparing: 90, domain.StatusPendingPayment: 30})

	// The age counts from the moment the order entered the status.
	if err := f.apply(old, domain.DriverAssigned{}); err != nil {
		t.Fatal(err)
	}
	measure(map[domain.Status]float64{domain.StatusPreparing: 30, domain.StatusPendingPayment: 30})

	f.clock.now = f.clock.now.Add(timeouts.Delivery)
	f.expire(2)
	measure(map[domain.Status]float64{domain.StatusDriverAssigned: timeouts.Delivery.Seconds()})
}
