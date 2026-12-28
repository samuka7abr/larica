package order_test

import (
	"errors"
	"testing"

	"github.com/samuka7abr/larica/internal/order"
)

// The diagram in docs/PRD.md, written by hand so that it does not depend on
// the table used by the implementation.
var diagram = map[[2]order.Status]bool{
	{order.StatusPendingPayment, order.StatusAwaitingRestaurant}: true,
	{order.StatusPendingPayment, order.StatusCancelled}:          true,
	{order.StatusAwaitingRestaurant, order.StatusPreparing}:      true,
	{order.StatusAwaitingRestaurant, order.StatusRefunding}:      true,
	{order.StatusPreparing, order.StatusDriverAssigned}:          true,
	{order.StatusPreparing, order.StatusRefunding}:               true,
	{order.StatusDriverAssigned, order.StatusPickedUp}:           true,
	{order.StatusPickedUp, order.StatusDelivered}:                true,
	{order.StatusRefunding, order.StatusCancelled}:               true,
}

func TestTransitionMatrix(t *testing.T) {
	if got := len(order.Statuses()); got != 8 {
		t.Fatalf("got %d statuses, want the 8 in the diagram", got)
	}
	for _, from := range order.Statuses() {
		for _, to := range order.Statuses() {
			t.Run(string(from)+" to "+string(to), func(t *testing.T) {
				err := from.CheckTransition(to)
				if diagram[[2]order.Status{from, to}] {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				var invalid *order.InvalidTransitionError
				if !errors.As(err, &invalid) {
					t.Fatalf("got %v, want InvalidTransitionError", err)
				}
				if invalid.From != from || invalid.To != to {
					t.Fatalf("error reports %s to %s", invalid.From, invalid.To)
				}
			})
		}
	}
}

func TestUnknownStatusHasNoTransitions(t *testing.T) {
	unknown := order.Status("lost")
	for _, status := range order.Statuses() {
		if unknown.CheckTransition(status) == nil {
			t.Errorf("unknown status moved to %s", status)
		}
		if status.CheckTransition(unknown) == nil {
			t.Errorf("%s moved to an unknown status", status)
		}
	}
}

func TestFinalStatuses(t *testing.T) {
	final := map[order.Status]bool{order.StatusDelivered: true, order.StatusCancelled: true}
	for _, status := range order.Statuses() {
		if got := status.Final(); got != final[status] {
			t.Errorf("%s: Final() = %v", status, got)
		}
	}
}

func TestCustomerCancellation(t *testing.T) {
	// Before the payment there is nothing to refund.
	allowed := map[order.Status]order.Status{
		order.StatusPendingPayment:     order.StatusCancelled,
		order.StatusAwaitingRestaurant: order.StatusRefunding,
	}
	for _, status := range order.Statuses() {
		t.Run(string(status), func(t *testing.T) {
			next, err := status.CancelByCustomer()
			want, ok := allowed[status]
			if !ok {
				if !errors.Is(err, order.ErrNotCancellable) {
					t.Fatalf("got %v, want ErrNotCancellable", err)
				}
				return
			}
			if err != nil || next != want {
				t.Fatalf("got %q, %v, want %q", next, err, want)
			}
			if err := status.CheckTransition(next); err != nil {
				t.Fatalf("cancellation outside the diagram: %v", err)
			}
		})
	}
}
