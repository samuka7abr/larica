// Package payment holds the domain of the Payment service. It has no I/O.
package payment

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// Status is the situation of a payment.
type Status string

// Pending never outlives the transaction that asks the provider.
const (
	StatusPending  Status = "pending"
	StatusApproved Status = "approved"
	StatusDeclined Status = "declined"
	StatusRefunded Status = "refunded"
)

// DeclineReason explains a refused charge.
type DeclineReason string

// Reasons for refusing a charge.
const (
	DeclineInsufficientFunds DeclineReason = "insufficient_funds"
	DeclineCardRefused       DeclineReason = "card_refused"
	DeclineProviderError     DeclineReason = "provider_error"
)

// Payment is the only charge of an order.
type Payment struct {
	ID            uuid.UUID
	OrderID       uuid.UUID
	CustomerID    string
	AmountCents   int64
	Status        Status
	DeclineReason DeclineReason
	// ProviderReference is what the provider calls this charge.
	ProviderReference string
}

// ErrUnavailable means that the provider refused the call and knows of no
// operation with the key, not even from an earlier call. In any other error,
// like a timeout, the operation may have been done.
var ErrUnavailable = errors.New("payment provider is unavailable")

// Charge is the final answer of the provider.
type Charge struct {
	Reference     string
	Approved      bool
	DeclineReason DeclineReason
}

// Provider moves the money. Repeating a call with the same key returns the
// first answer and does not move it again.
type Provider interface {
	Charge(ctx context.Context, key string, amountCents int64) (Charge, error)
	Refund(ctx context.Context, key, chargeReference string, amountCents int64) error
}

// ChargeKey identifies the charge of an order. It depends only on the order,
// so an attempt after a crash is recognized by the provider.
func ChargeKey(orderID uuid.UUID) string { return "charge:" + orderID.String() }

// RefundKey identifies the refund of an order.
func RefundKey(orderID uuid.UUID) string { return "refund:" + orderID.String() }

// Event is something the Payment service tells the others.
type Event interface{ event() }

// Approved means that the order was charged.
type Approved struct {
	PaymentID   uuid.UUID
	AmountCents int64
}

// Declined means that nothing was charged.
type Declined struct {
	PaymentID uuid.UUID
	Reason    DeclineReason
}

// Refunded means that the money was returned.
type Refunded struct {
	PaymentID   uuid.UUID
	AmountCents int64
}

func (Approved) event() {}
func (Declined) event() {}
func (Refunded) event() {}
