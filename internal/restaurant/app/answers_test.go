package app_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/events"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

// answering has a database and no Kafka: what the consumer would do is called
// directly. The clock is moved by hand.
type answering struct {
	*fixture
	menu  *app.Menu
	clock time.Time
}

func newAnswering(t *testing.T) *answering {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	a := &answering{menu: app.NewMenu(postgres.NewStore(pool)), clock: now}
	a.fixture = &fixture{t: t, pool: pool, approvals: app.NewApprovals(pool, postgres.NewStore(pool), events.Encode, uuid.New, func() time.Time { return a.clock })}
	return a
}

// ask records an order of the demo restaurant, with a minute to answer.
func (a *answering) ask() uuid.UUID {
	a.t.Helper()
	approval := restaurant.Approval{
		OrderID: uuid.New(), RestaurantID: demo, ExpiresAt: now.Add(time.Minute), State: restaurant.Pending,
		Items: []restaurant.ApprovalItem{{MenuItemID: "classic-burger", Name: "Burger", Quantity: 2, UnitPriceCents: 100}},
	}
	a.inTx(func(ctx context.Context, tx pgx.Tx) error { return a.approvals.Requested(ctx, tx, approval) })
	return approval.OrderID
}

func (a *answering) cancel(orderID uuid.UUID) {
	a.t.Helper()
	a.inTx(func(ctx context.Context, tx pgx.Tx) error { return a.approvals.Cancelled(ctx, tx, orderID) })
}

func (a *answering) inTx(do func(context.Context, pgx.Tx) error) {
	a.t.Helper()
	err := pgx.BeginFunc(a.t.Context(), a.pool, func(tx pgx.Tx) error { return do(a.t.Context(), tx) })
	if err != nil {
		a.t.Error(err)
	}
}

func (a *answering) accept(orderID uuid.UUID) error {
	_, err := a.approvals.Accept(a.t.Context(), demo, orderID)
	return err
}

func (a *answering) reject(orderID uuid.UUID) error {
	_, err := a.approvals.Reject(a.t.Context(), demo, orderID, restaurant.TooBusy)
	return err
}

func (a *answering) pending() []uuid.UUID {
	a.t.Helper()
	approvals, err := a.approvals.Pending(a.t.Context(), demo)
	if err != nil {
		a.t.Fatal(err)
	}
	var ids []uuid.UUID
	for _, approval := range approvals {
		ids = append(ids, approval.OrderID)
	}
	return ids
}

func TestAnsweringTwiceIsOneEvent(t *testing.T) {
	a := newAnswering(t)
	accepted := a.ask()
	a.clock = now.Add(time.Millisecond) // the list is the oldest first
	rejected := a.ask()
	if got := a.pending(); !slices.Equal(got, []uuid.UUID{accepted, rejected}) {
		t.Fatalf("got pending %v", got)
	}
	for range 2 {
		if err := errors.Join(a.accept(accepted), a.reject(rejected)); err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{a.reject(accepted), a.accept(rejected)} {
		if !errors.Is(err, restaurant.ErrAnswered) {
			t.Errorf("got %v", err)
		}
	}
	a.assert(accepted, "accepted", 1)
	a.assert(rejected, "rejected too_busy", 1)
	if got := a.answers(accepted)[0]; got.GetMetadata().GetType() != "restaurant.accepted" ||
		got.GetRestaurantAccepted().GetRestaurantId() != demo {
		t.Errorf("got %v", got)
	}
	if got := a.pending(); len(got) != 0 {
		t.Errorf("got pending %v", got)
	}
}

func TestNoAnswerAfterTheDeadlineOrTheCancellation(t *testing.T) {
	a := newAnswering(t)
	cancelled, late := a.ask(), a.ask()
	a.cancel(cancelled)
	a.clock = now.Add(time.Minute)

	if got := a.pending(); len(got) != 0 {
		t.Errorf("got pending %v", got)
	}
	for _, answer := range []func(uuid.UUID) error{a.accept, a.reject} {
		if err := answer(cancelled); !errors.Is(err, restaurant.ErrCancelled) {
			t.Errorf("cancelled: got %v", err)
		}
		if err := answer(late); !errors.Is(err, restaurant.ErrExpired) {
			t.Errorf("late: got %v", err)
		}
	}
	a.assert(cancelled, "cancelled", 0)
	a.assert(late, "pending", 0)
}

func TestOnlyItsOwnOrdersExist(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	others, err := a.approvals.Pending(t.Context(), "pizza-place")
	if err != nil || len(others) != 0 {
		t.Fatalf("got %v, %v", others, err)
	}
	_, other := a.approvals.Accept(t.Context(), "pizza-place", orderID)
	for _, err := range []error{other, a.accept(uuid.New())} {
		if !errors.Is(err, restaurant.ErrOrderNotFound) {
			t.Errorf("got %v", err)
		}
	}
	a.assert(orderID, "pending", 0)
}

func TestAcceptingWhatIsNoLongerSoldRejectsIt(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	gone := restaurant.Item{ID: "classic-burger", Name: "Burger", PriceCents: 100}
	if err := a.menu.SaveItem(t.Context(), demo, gone); err != nil {
		t.Fatal(err)
	}

	if err := a.accept(orderID); !errors.Is(err, restaurant.ErrCannotPrepare) {
		t.Fatalf("got %v", err)
	}
	if err := a.accept(orderID); !errors.Is(err, restaurant.ErrAnswered) {
		t.Fatalf("got %v", err)
	}
	a.assert(orderID, "rejected item_unavailable", 1)
}

func TestAnsweringWhileOrderCancels(t *testing.T) {
	a := newAnswering(t)
	for range 20 {
		orderID := a.ask()
		var both sync.WaitGroup
		var answered error
		both.Go(func() { answered = a.accept(orderID) })
		both.Go(func() { a.cancel(orderID) })
		both.Wait()

		// Whoever came first, the order ends up cancelled.
		events := 1
		if errors.Is(answered, restaurant.ErrCancelled) {
			events = 0
		} else if answered != nil {
			t.Fatal(answered)
		}
		a.assert(orderID, "cancelled", events)
	}
}
