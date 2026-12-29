// Package notification decides what the customer is told about an order.
package notification

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Status is where an order is, in the words of the Order service.
type Status string

// The states of an order.
const (
	PendingPayment     Status = "pending_payment"
	AwaitingRestaurant Status = "awaiting_restaurant"
	Preparing          Status = "preparing"
	DriverAssigned     Status = "driver_assigned"
	PickedUp           Status = "picked_up"
	Delivered          Status = "delivered"
	Refunding          Status = "refunding"
	Cancelled          Status = "cancelled"
)

// Reason is why an order was cancelled, empty when unknown.
type Reason string

// Kind identifies a notice. An order gets each one at most once.
type Kind string

// The notices of an order.
const (
	PaymentApproved Kind = "payment_approved"
	Accepted        Kind = "accepted"
	DriverOnTheWay  Kind = "driver_on_the_way"
	OutForDelivery  Kind = "out_for_delivery"
	Arriving        Kind = "driver_nearby"
	Completed       Kind = "delivered"
	RefundStarted   Kind = "refunding"
	Ended           Kind = "cancelled"
)

// Notice is one thing to tell the customer.
type Notice struct {
	Kind Kind
	Text string
	// Step is the place of the notice in the life of an order. One with a lower
	// step than a notice already sent is out of date.
	Step int
}

// Trace is the W3C Trace Context of the event, to send the notice within it.
type Trace struct{ Parent, State string }

// Event is what every event that may cause a notice has.
type Event struct {
	ID         uuid.UUID
	OrderID    uuid.UUID
	OccurredAt time.Time
	Trace      Trace
}

// StatusChange is an order that moved from a state to another.
type StatusChange struct {
	Event
	CustomerID        string
	Previous, Current Status
	Reason            Reason
}

var explanations = map[Reason]string{
	"payment_declined":    "the payment was declined",
	"payment_timeout":     "the payment took too long",
	"customer_request":    "you asked for it",
	"restaurant_rejected": "the restaurant could not accept it",
	"restaurant_timeout":  "the restaurant did not answer in time",
	"no_driver_available": "no driver was available",
}

// ForStatus returns false when there is nothing to tell, as for a new order:
// the customer has just placed it.
func ForStatus(previous, current Status, reason Reason) (Notice, bool) {
	cancelled := "Your order was cancelled"
	if why := explanations[reason]; why != "" {
		cancelled += " because " + why
	}
	cancelled += "."

	switch current {
	case AwaitingRestaurant:
		return Notice{PaymentApproved, "Payment approved. Waiting for the restaurant to confirm your order.", 1}, true
	case Preparing:
		return Notice{Accepted, "The restaurant accepted your order.", 2}, true
	case DriverAssigned:
		return Notice{DriverOnTheWay, "A driver is heading to the restaurant.", 3}, true
	case PickedUp:
		return Notice{OutForDelivery, "Your order is out for delivery.", 4}, true
	case Delivered:
		return Notice{Completed, "Your order was delivered.", 6}, true
	case Refunding:
		return Notice{RefundStarted, cancelled + " A refund is on its way.", 7}, true
	case Cancelled:
		if previous == Refunding {
			cancelled = "The refund of your cancelled order is complete."
		}
		return Notice{Ended, cancelled, 8}, true
	default:
		return Notice{}, false
	}
}

// DriverNearby is the notice of a driver that is about to arrive.
func DriverNearby() Notice { return Notice{Arriving, "Your order is arriving.", 5} }

// Message is a notice on its way to a customer.
type Message struct {
	OrderID    uuid.UUID
	CustomerID string
	Kind       Kind
	Text       string
}

// Provider delivers messages. The order and the kind identify one: sending it
// again must not reach the customer twice.
type Provider interface {
	Send(ctx context.Context, message Message) error
}

// Overtaken tells whether a pending notice is no longer news: a later one was
// already sent, or it announces the arrival of an order that is over. sent is
// the highest step sent, and recorded the highest one known.
func Overtaken(n Notice, sent, recorded int) bool {
	return n.Step < sent || n.Kind == Arriving && recorded > DriverNearby().Step
}
