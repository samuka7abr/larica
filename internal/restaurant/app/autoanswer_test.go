package app_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

// drain answers until there is nothing left to answer.
func drain(t *testing.T, auto *app.AutoAnswer) {
	t.Helper()
	for {
		answered, err := auto.Next(t.Context())
		if err != nil {
			t.Error(err)
		}
		if !answered {
			return
		}
	}
}

func TestAnswersAfterTheDelay(t *testing.T) {
	a := newAnswering(t)
	auto := app.NewAutoAnswer(a.approvals, 10*time.Second, 0)
	orderID := a.ask()

	a.clock = now.Add(10*time.Second - time.Millisecond)
	drain(t, auto)
	a.assert(orderID, "pending", 0)

	a.clock = now.Add(10 * time.Second)
	drain(t, auto)
	a.assert(orderID, "accepted", 1)
}

// The deadline can pass while an order is being answered: what counts is the
// time at which it was picked.
func TestAnswersWithTheTimeAtWhichItPickedTheOrder(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	calls := 0
	slow := app.NewApprovals(pg.NewStore(a.pool), uuid.New, func() time.Time {
		calls++
		return now.Add(time.Duration(calls-1) * time.Hour)
	})
	drain(t, app.NewAutoAnswer(slow, 0, 0))
	a.assert(orderID, "accepted", 1)
}

func TestRejectRate(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	drain(t, app.NewAutoAnswer(a.approvals, 0, 1))
	a.assert(orderID, "rejected too_busy", 1)
}

func TestAnswersOnlyWhatIsOpen(t *testing.T) {
	a := newAnswering(t)
	cancelled, late := a.ask(), a.ask()
	a.cancel(cancelled)
	a.clock = now.Add(time.Minute)

	drain(t, app.NewAutoAnswer(a.approvals, 0, 0))
	a.assert(cancelled, "cancelled", 0)
	a.assert(late, "pending", 0)
}

func TestDoesNotAcceptWhatIsNoLongerSold(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	gone := domain.Item{ID: "classic-burger", Name: "Burger", PriceCents: 100}
	if err := a.menu.SaveItem(t.Context(), demo, gone); err != nil {
		t.Fatal(err)
	}
	drain(t, app.NewAutoAnswer(a.approvals, 0, 0))
	a.assert(orderID, "rejected item_unavailable", 1)
}

func TestTwoInstancesAnswerEachOrderOnce(t *testing.T) {
	a := newAnswering(t)
	var orders []uuid.UUID
	for range 20 {
		orders = append(orders, a.ask())
	}
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() { drain(t, app.NewAutoAnswer(a.approvals, 0, 0.5)) })
	}
	both.Wait()

	for _, orderID := range orders {
		if got := a.answers(orderID); len(got) != 1 {
			t.Fatalf("got %d events of %s", len(got), orderID)
		}
	}
}

func TestRunAnswersUntilItIsStopped(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- app.NewAutoAnswer(a.approvals, 0, 0).Run(ctx) }()

	testenv.Eventually(t, patience, func() error {
		if got := a.states(orderID); got[0] != "accepted" {
			return errors.New(got[0])
		}
		return nil
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

// One answer at a time does not keep up with 100 orders/s.
func TestASlowAnswerDoesNotHoldTheOthers(t *testing.T) {
	a := newAnswering(t)
	orderID := a.ask()
	release := make(chan struct{})
	var calls atomic.Int32
	slow := app.NewApprovals(pg.NewStore(a.pool), uuid.New, func() time.Time {
		if calls.Add(1) == 1 {
			<-release
		}
		return now
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- app.NewAutoAnswer(slow, 0, 0).Run(ctx) }()
	t.Cleanup(func() {
		close(release)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})

	testenv.Eventually(t, patience, func() error {
		if got := a.states(orderID); got[0] != "accepted" {
			return errors.New(got[0])
		}
		return nil
	})
}
