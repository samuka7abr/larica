package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/notification/domain"
)

// Tx records what the customers have to be told, inside the transaction of the
// event being consumed.
type Tx interface {
	// SaveOrder registers the order. An empty customerID means that the owner is
	// not known yet, and a known one is never replaced.
	SaveOrder(ctx context.Context, orderID uuid.UUID, customerID string, now time.Time) error
	// AddNotice records a notice, and the order as SaveOrder does. It returns
	// false when the order already has a notice of this kind.
	AddNotice(ctx context.Context, customerID string, event domain.Event, notice domain.Notice, now time.Time) (bool, error)
}

// Queue has the recorded notices that wait to be sent.
type Queue interface {
	// ClaimOrder reserves until claimedUntil an order with a known owner and
	// pending notices. It returns false when none is due.
	ClaimOrder(ctx context.Context, now, claimedUntil time.Time) (Order, bool, error)
	// Release gives the order back, to be looked at again from next on.
	Release(ctx context.Context, order Order, next time.Time, attempts int) error
	// Mark closes a pending notice as Sent or Skipped.
	Mark(ctx context.Context, orderID uuid.UUID, kind domain.Kind, state State, now time.Time) error
}

// Provider delivers messages. The order and the kind identify one: sending it
// again must not reach the customer twice.
type Provider interface {
	Send(ctx context.Context, message domain.Message) error
}

// State is whether a notice still has to be sent.
type State string

// The states of a notice.
const (
	Pending State = "pending"
	Sent    State = "sent"
	Skipped State = "skipped"
)

// Order is an order reserved by a sender.
type Order struct {
	ID         uuid.UUID
	CustomerID string
	// Attempts that failed in a row.
	Attempts int
	// Notices of the order, sent or not, in the sequence of its life.
	Notices []Notice
	// ClaimedUntil is when the reservation ends.
	ClaimedUntil time.Time
}

// Notice is a recorded notice.
type Notice struct {
	domain.Notice
	State State
	Trace domain.Trace
}
