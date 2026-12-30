package app_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/order/domain"
)

func (f *fixture) approve(id uuid.UUID) {
	f.t.Helper()
	if err := f.apply(id, domain.PaymentApproved{PaymentID: "payment-1"}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) expire(want int) {
	f.t.Helper()
	if expired, err := f.saga.ExpireAll(f.t.Context()); err != nil || expired != want {
		f.t.Fatalf("%d orders expired, want %d, %v", expired, want, err)
	}
}

// count returns how many events of the type the order has in the outbox.
func (f *fixture) count(id uuid.UUID, eventType string) (n int) {
	f.t.Helper()
	rows, err := f.pool.Query(f.t.Context(), "SELECT payload FROM outbox WHERE key = $1", id.String())
	if err != nil {
		f.t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		f.t.Fatal(err)
	}
	for _, payload := range payloads {
		event := &ordersv1.OrderEvent{}
		if err := proto.Unmarshal(payload, event); err != nil {
			f.t.Fatal(err)
		}
		if event.GetMetadata().GetType() == eventType {
			n++
		}
	}
	return n
}

func TestDeadlinesSurviveARestart(t *testing.T) {
	f := newFixture(t)
	unpaid, waiting, preparing := f.create(), f.create(), f.create()
	f.approve(waiting)
	f.approve(preparing)
	if err := f.apply(preparing, domain.RestaurantAccepted{}); err != nil {
		t.Fatal(err)
	}
	f.expire(0)
	f.restart()

	f.clock.now = f.clock.now.Add(timeouts.Payment)
	f.expire(1)
	f.assertStatus(unpaid, domain.StatusCancelled)
	f.assertStatus(waiting, domain.StatusAwaitingRestaurant)

	f.clock.now = f.clock.now.Add(timeouts.Restaurant)
	f.expire(1)
	f.assertStatus(waiting, domain.StatusRefunding)
	f.assertStatus(preparing, domain.StatusPreparing)
	if f.count(unpaid, "payment.refund_requested") != 0 || f.count(waiting, "payment.refund_requested") != 1 {
		t.Fatal("only the paid order needs a refund")
	}
}

func TestInstancesShareTheExpiration(t *testing.T) {
	f := newFixture(t)
	const orders = 20
	for range orders {
		f.create()
	}
	f.clock.now = f.clock.now.Add(timeouts.Payment)

	totals := make(chan int, 4)
	var wg sync.WaitGroup
	for range cap(totals) {
		wg.Go(func() {
			expired, err := f.saga.ExpireAll(t.Context())
			if err != nil {
				t.Error(err)
			}
			totals <- expired
		})
	}
	wg.Wait()
	close(totals)
	sum := 0
	for expired := range totals {
		sum += expired
	}
	if sum != orders {
		t.Fatalf("%d orders expired, want %d", sum, orders)
	}
}

func TestLateApprovalIsRefundedAndTheOrderStaysCancelled(t *testing.T) {
	f := newFixture(t)
	id := f.create()
	f.clock.now = f.clock.now.Add(timeouts.Payment)
	f.expire(1)

	f.approve(id)
	f.approve(id) // announced again by another event
	if err := f.apply(id, domain.PaymentRefunded{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusCancelled)
	if n := f.count(id, "payment.refund_requested"); n != 1 {
		t.Fatalf("asked for %d refunds, want 1", n)
	}
}

func TestAcceptanceAfterTheDeadlineIsIgnored(t *testing.T) {
	f := newFixture(t)
	id := f.create()
	f.approve(id)
	f.clock.now = f.clock.now.Add(timeouts.Restaurant)
	// Whichever comes first, the acceptance or the expiration.
	if err := f.apply(id, domain.RestaurantAccepted{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusAwaitingRestaurant)
	f.expire(1)
	if err := f.apply(id, domain.RestaurantAccepted{}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(id, domain.StatusRefunding)
}

func TestAcceptanceAndCancellationRace(t *testing.T) {
	f := newFixture(t)
	winners := map[domain.Status]int{}
	for range 30 {
		id := f.create()
		f.approve(id)

		var acceptance, cancellation error
		var wg sync.WaitGroup
		wg.Go(func() { acceptance = f.apply(id, domain.RestaurantAccepted{}) })
		wg.Go(func() { _, cancellation = f.orders.Cancel(t.Context(), "alice", id) })
		wg.Wait()
		if acceptance != nil {
			t.Fatal(acceptance)
		}

		o, err := f.orders.Get(t.Context(), "alice", id)
		if err != nil {
			t.Fatal(err)
		}
		winners[o.Status]++
		deliveries, refunds := f.count(id, "delivery.requested"), f.count(id, "payment.refund_requested")
		switch o.Status {
		case domain.StatusPreparing:
			if !errors.Is(cancellation, domain.ErrNotCancellable) || deliveries != 1 || refunds != 0 {
				t.Fatalf("accepted: cancellation %v, %d deliveries, %d refunds", cancellation, deliveries, refunds)
			}
		case domain.StatusRefunding:
			if cancellation != nil || deliveries != 0 || refunds != 1 {
				t.Fatalf("cancelled: cancellation %v, %d deliveries, %d refunds", cancellation, deliveries, refunds)
			}
		default:
			t.Fatalf("order is %s", o.Status)
		}
	}
	t.Logf("winners: %v", winners)
}
