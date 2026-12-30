package domain_test

import (
	"errors"
	"testing"

	"github.com/samuka7abr/larica/internal/order/domain"
)

// The diagram in docs/PRD.md, written by hand so that it does not depend on
// the table used by the implementation.
var diagram = map[[2]domain.Status]bool{
	{domain.StatusPendingPayment, domain.StatusAwaitingRestaurant}: true,
	{domain.StatusPendingPayment, domain.StatusCancelled}:          true,
	{domain.StatusAwaitingRestaurant, domain.StatusPreparing}:      true,
	{domain.StatusAwaitingRestaurant, domain.StatusRefunding}:      true,
	{domain.StatusPreparing, domain.StatusDriverAssigned}:          true,
	{domain.StatusPreparing, domain.StatusRefunding}:               true,
	{domain.StatusDriverAssigned, domain.StatusPickedUp}:           true,
	{domain.StatusPickedUp, domain.StatusDelivered}:                true,
	{domain.StatusRefunding, domain.StatusCancelled}:               true,
}

func TestTransitionMatrix(t *testing.T) {
	if got := len(domain.Statuses()); got != 8 {
		t.Fatalf("got %d statuses, want the 8 in the diagram", got)
	}
	for _, from := range domain.Statuses() {
		for _, to := range domain.Statuses() {
			t.Run(string(from)+" to "+string(to), func(t *testing.T) {
				err := from.CheckTransition(to)
				if diagram[[2]domain.Status{from, to}] {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				var invalid *domain.InvalidTransitionError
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
	unknown := domain.Status("lost")
	for _, status := range domain.Statuses() {
		if unknown.CheckTransition(status) == nil {
			t.Errorf("unknown status moved to %s", status)
		}
		if status.CheckTransition(unknown) == nil {
			t.Errorf("%s moved to an unknown status", status)
		}
	}
}

func TestFinalStatuses(t *testing.T) {
	final := map[domain.Status]bool{domain.StatusDelivered: true, domain.StatusCancelled: true}
	for _, status := range domain.Statuses() {
		if got := status.Final(); got != final[status] {
			t.Errorf("%s: Final() = %v", status, got)
		}
	}
}

func TestCustomerCancellation(t *testing.T) {
	// Before the payment there is nothing to refund.
	allowed := map[domain.Status]domain.Status{
		domain.StatusPendingPayment:     domain.StatusCancelled,
		domain.StatusAwaitingRestaurant: domain.StatusRefunding,
	}
	for _, status := range domain.Statuses() {
		t.Run(string(status), func(t *testing.T) {
			next, err := status.CancelByCustomer()
			want, ok := allowed[status]
			if !ok {
				if !errors.Is(err, domain.ErrNotCancellable) {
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
