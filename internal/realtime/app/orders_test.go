package app

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/realtime/domain"
)

var start = time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)

func change(previous, current domain.Status) domain.StatusChange {
	return domain.StatusChange{CustomerID: "alice", Previous: previous, Current: current}
}

func watch(t *testing.T, orders *Orders, id uuid.UUID) *Watch {
	t.Helper()
	w, err := orders.Watch("alice", id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w
}

// current returns the state that a new watch would start with.
func current(t *testing.T, orders *Orders, id uuid.UUID) domain.State {
	t.Helper()
	return <-watch(t, orders, id).States()
}

func TestStatusNeverGoesBack(t *testing.T) {
	orders, id := NewOrders(time.Now), uuid.New()
	history := []domain.StatusChange{change("", "pending_payment"), change("pending_payment", "awaiting_restaurant"), change("awaiting_restaurant", "preparing")}
	for _, event := range append(history, history...) { // the relay repeats a whole batch
		orders.ChangeStatus(id, start, event)
	}
	if got := current(t, orders, id).Status; got != "preparing" {
		t.Fatalf("got %q", got)
	}
}

func TestOrderSeenFromTheMiddle(t *testing.T) {
	orders, id := NewOrders(time.Now), uuid.New()
	orders.ChangeStatus(id, start, change("driver_assigned", domain.StatusPickedUp))
	if got := current(t, orders, id); got.Status != domain.StatusPickedUp || !got.UpdatedAt.Equal(start) {
		t.Fatalf("got %+v", got)
	}
}

func TestDriverNearbyWaitsForThePickup(t *testing.T) {
	orders, id := NewOrders(time.Now), uuid.New()
	orders.DriverNearby(id, start)
	if _, err := orders.Watch("alice", id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v for an order without an owner", err)
	}
	orders.ChangeStatus(id, start, change("preparing", "driver_assigned"))
	w := watch(t, orders, id)
	orders.ChangeStatus(id, start, change("driver_assigned", domain.StatusPickedUp))
	orders.DriverNearby(id, start) // repeated
	orders.ChangeStatus(id, start, change(domain.StatusPickedUp, domain.StatusDelivered))
	for _, want := range []domain.State{{Status: "driver_assigned"}, {Status: domain.StatusPickedUp, Nearby: true}, {Status: domain.StatusDelivered}} {
		if got := <-w.States(); got.Status != want.Status || got.Nearby != want.Nearby {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
}

func TestSlowWatchIsDroppedAlone(t *testing.T) {
	orders, id := NewOrders(time.Now), uuid.New()
	orders.ChangeStatus(id, start, change("", "a"))
	slow, fast := watch(t, orders, id), watch(t, orders, id)
	<-fast.States()
	for i := range queueSize {
		event := change("a", "b")
		if i%2 == 1 {
			event = change("b", "a")
		}
		orders.ChangeStatus(id, start, event)
		if got := <-fast.States(); got.Status != event.Current {
			t.Fatalf("got %+v, want %s", got, event.Current)
		}
	}
	for range queueSize {
		<-slow.States()
	}
	if _, open := <-slow.States(); open {
		t.Error("the slow watch goes on")
	}
}

func TestOldOrdersAreForgotten(t *testing.T) {
	now := start
	orders := NewOrders(func() time.Time { return now })
	finished, stuck := uuid.New(), uuid.New()
	orders.ChangeStatus(finished, start, change(domain.StatusPickedUp, domain.StatusDelivered))
	orders.ChangeStatus(stuck, start, change("driver_assigned", domain.StatusPickedUp))
	expect := func(after time.Duration, id uuid.UUID, known bool) {
		t.Helper()
		now = start.Add(after)
		orders.forget()
		w, err := orders.Watch("alice", id)
		if (err == nil) != known {
			t.Errorf("after %s: got %v, want known = %v", after, err, known)
		}
		if err == nil {
			w.Close()
		}
	}
	expect(time.Hour, finished, true)
	expect(time.Hour+time.Second, finished, false)
	expect(Window, stuck, true)
	following := watch(t, orders, stuck)
	expect(Window+time.Second, stuck, true) // someone is still there
	following.Close()
	expect(Window+time.Second, stuck, false)
}
