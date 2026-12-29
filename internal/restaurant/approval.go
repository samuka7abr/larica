package restaurant

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// ApprovalState is where the answer to an order stands. There is no "expired":
// it is a pending approval whose ExpiresAt has passed.
type ApprovalState string

// The states of an approval.
const (
	Pending   ApprovalState = "pending"
	Accepted  ApprovalState = "accepted"
	Rejected  ApprovalState = "rejected"
	Cancelled ApprovalState = "cancelled"
)

// Reason is why an order was rejected.
type Reason string

// The reasons of the contract.
const (
	Closed          Reason = "closed"
	ItemUnavailable Reason = "item_unavailable"
	TooBusy         Reason = "too_busy"
)

// Valid tells whether the reason is one of the contract.
func (r Reason) Valid() bool { return r == Closed || r == ItemUnavailable || r == TooBusy }

// Errors of answering an order.
var (
	ErrOrderNotFound = errors.New("order not found")
	// ErrCannotPrepare means that the order was rejected instead of accepted.
	ErrCannotPrepare = errors.New("an item is no longer available, the order was rejected")
	ErrExpired       = errors.New("the time to answer has passed")
	ErrAnswered      = errors.New("the order has another answer")
	ErrCancelled     = errors.New("the order was cancelled")
)

// ApprovalItem is what the customer asked for, as Order recorded it.
type ApprovalItem struct {
	MenuItemID     string `json:"menu_item_id"`
	Name           string `json:"name"`
	Quantity       uint32 `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

// Approval is an order that the restaurant has to answer, or already did.
type Approval struct {
	OrderID      uuid.UUID
	RestaurantID string
	Items        []ApprovalItem
	ExpiresAt    time.Time
	State        ApprovalState
	// Reason is empty unless the order was rejected.
	Reason Reason
	// Traceparent is the trace of the order, to answer in it.
	Traceparent          string
	CreatedAt, UpdatedAt time.Time
}

// Open tells whether the order still waits for an answer.
func (a Approval) Open(now time.Time) bool { return a.State == Pending && now.Before(a.ExpiresAt) }

// TotalCents is what the customer pays for the items.
func (a Approval) TotalCents() int64 {
	var total int64
	for _, item := range a.Items {
		total += int64(item.Quantity) * item.UnitPriceCents
	}
	return total
}

// Accept returns false when the order was already accepted.
func (a *Approval) Accept(now time.Time) (bool, error) { return a.answer(Accepted, "", now) }

// Reject returns false when the order was already rejected, whatever the reason
// given then.
func (a *Approval) Reject(reason Reason, now time.Time) (bool, error) {
	return a.answer(Rejected, reason, now)
}

func (a *Approval) answer(state ApprovalState, reason Reason, now time.Time) (bool, error) {
	switch {
	case a.State == state:
		return false, nil
	case a.State == Cancelled:
		return false, ErrCancelled
	case a.State != Pending:
		return false, ErrAnswered
	case !a.Open(now):
		return false, ErrExpired
	}
	a.State, a.Reason, a.UpdatedAt = state, reason, now
	return true, nil
}

// Sells tells whether every item of the order is on the menu and available.
func (m Menu) Sells(items []ApprovalItem) bool {
	available := make(map[string]bool, len(m.Items))
	for _, item := range m.Items {
		available[item.ID] = item.Available
	}
	for _, item := range items {
		if !available[item.MenuItemID] {
			return false
		}
	}
	return true
}
