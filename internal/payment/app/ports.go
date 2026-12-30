package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/payment/domain"
)

// Tx is the payments inside one transaction, the one of the command being
// consumed.
type Tx interface {
	// Insert returns false when the order already has a payment.
	Insert(ctx context.Context, p domain.Payment, now time.Time) (bool, error)
	// Lock holds the payment of an order until the transaction ends. It returns
	// domain.ErrNotFound when there is none.
	Lock(ctx context.Context, orderID uuid.UUID) (domain.Payment, error)
	Update(ctx context.Context, p domain.Payment, now time.Time) error
	// Publish puts the event in the outbox, to leave when the transaction commits.
	Publish(ctx context.Context, eventID, orderID uuid.UUID, at time.Time, event domain.Event) error
}

// Provider moves money. An operation with a key already seen returns the first
// result without moving anything again.
type Provider interface {
	Charge(ctx context.Context, key string, amountCents int64) (domain.Charge, error)
	Refund(ctx context.Context, key, reference string, amountCents int64) error
}
