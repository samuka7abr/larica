// Package domain holds the domain of the Order service. It has no I/O.
package domain

import (
	"errors"
	"fmt"
	"slices"
)

// Status is a step of the saga.
type Status string

// Every step of the diagram in docs/PRD.md.
const (
	StatusPendingPayment     Status = "pending_payment"
	StatusAwaitingRestaurant Status = "awaiting_restaurant"
	StatusPreparing          Status = "preparing"
	StatusDriverAssigned     Status = "driver_assigned"
	StatusPickedUp           Status = "picked_up"
	StatusDelivered          Status = "delivered"
	StatusRefunding          Status = "refunding"
	StatusCancelled          Status = "cancelled"
)

// ErrNotCancellable means that the customer can no longer cancel.
var ErrNotCancellable = errors.New("order can no longer be cancelled by the customer")

// InvalidTransitionError reports a transition that is not in the diagram.
type InvalidTransitionError struct {
	From, To Status
}

func (e *InvalidTransitionError) Error() string {
	return fmt.Sprintf("invalid order transition from %q to %q", e.From, e.To)
}

// Statuses returns every status, in the order of the happy path.
func Statuses() []Status {
	return []Status{
		StatusPendingPayment,
		StatusAwaitingRestaurant,
		StatusPreparing,
		StatusDriverAssigned,
		StatusPickedUp,
		StatusDelivered,
		StatusRefunding,
		StatusCancelled,
	}
}

func (s Status) next() []Status {
	switch s {
	case StatusPendingPayment:
		return []Status{StatusAwaitingRestaurant, StatusCancelled}
	case StatusAwaitingRestaurant:
		return []Status{StatusPreparing, StatusRefunding}
	case StatusPreparing:
		return []Status{StatusDriverAssigned, StatusRefunding}
	case StatusDriverAssigned:
		return []Status{StatusPickedUp}
	case StatusPickedUp:
		return []Status{StatusDelivered}
	case StatusRefunding:
		return []Status{StatusCancelled}
	default:
		return nil
	}
}

// CheckTransition returns an InvalidTransitionError when the order cannot move
// from s to the given status.
func (s Status) CheckTransition(to Status) error {
	if !slices.Contains(s.next(), to) {
		return &InvalidTransitionError{From: s, To: to}
	}
	return nil
}

// Final reports whether the saga ends in this status.
func (s Status) Final() bool {
	return s == StatusDelivered || s == StatusCancelled
}

// CancelByCustomer returns the status that follows a cancellation requested by
// the customer, allowed only until the restaurant accepts the order.
func (s Status) CancelByCustomer() (Status, error) {
	switch s {
	case StatusPendingPayment:
		return StatusCancelled, nil
	case StatusAwaitingRestaurant:
		return StatusRefunding, nil
	default:
		return "", ErrNotCancellable
	}
}
