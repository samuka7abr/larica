package domain

import (
	"errors"
	"fmt"
	"time"
)

// ErrUnexpectedReply means that the order is not waiting for the reply: it is
// late or repeated, and must be ignored.
var ErrUnexpectedReply = errors.New("order is not waiting for this reply")

// ErrNotExpired means that the current step still has time, or no deadline.
var ErrNotExpired = errors.New("order has not expired")

// Timeouts limits how long each step waits for its reply.
type Timeouts struct {
	Payment    time.Duration
	Restaurant time.Duration
	Delivery   time.Duration
}

// Reply is what another service answers to a command of the saga.
type Reply interface{ reply() }

// The replies, in the order of the happy path.
type (
	// PaymentApproved comes from Payment: the customer was charged.
	PaymentApproved struct{ PaymentID string }
	// PaymentDeclined comes from Payment: nothing was charged.
	PaymentDeclined struct{}
	// RestaurantAccepted comes from Restaurant.
	RestaurantAccepted struct{}
	// RestaurantRejected comes from Restaurant.
	RestaurantRejected struct{}
	// DriverAssigned comes from Delivery.
	DriverAssigned struct{}
	// NoDriverAvailable comes from Delivery, which already tried enough.
	NoDriverAvailable struct{}
	// OrderPickedUp comes from Delivery.
	OrderPickedUp struct{}
	// OrderDelivered comes from Delivery.
	OrderDelivered struct{}
	// PaymentRefunded comes from Payment: the money was returned.
	PaymentRefunded struct{}
)

func (PaymentApproved) reply()    {}
func (PaymentDeclined) reply()    {}
func (RestaurantAccepted) reply() {}
func (RestaurantRejected) reply() {}
func (DriverAssigned) reply()     {}
func (NoDriverAvailable) reply()  {}
func (OrderPickedUp) reply()      {}
func (OrderDelivered) reply()     {}
func (PaymentRefunded) reply()    {}

// Handle advances the saga and returns the events to publish, including the
// next command. Each reply counts only in the status that waits for it.
func (o *Order) Handle(reply Reply, timeouts Timeouts, now time.Time) ([]Event, error) {
	if approval, ok := reply.(PaymentApproved); ok && o.Status == StatusCancelled && o.PaymentID == "" {
		// The charge was already on its way when the order was cancelled.
		o.PaymentID, o.UpdatedAt = approval.PaymentID, now
		return []Event{o.refund()}, nil
	}
	if waiting := expectedIn(reply); o.Status != waiting {
		return nil, fmt.Errorf("%w: %T in status %q", ErrUnexpectedReply, reply, o.Status)
	}
	switch r := reply.(type) {
	case PaymentApproved:
		o.PaymentID = r.PaymentID
		deadline := now.Add(timeouts.Restaurant)
		events, err := o.advance(StatusAwaitingRestaurant, now, ApprovalRequested{
			RestaurantID: o.RestaurantID,
			Items:        o.Items,
			ExpiresAt:    deadline,
		})
		o.Deadline = deadline
		return events, err
	case PaymentDeclined:
		return o.stop(StatusCancelled, ReasonPaymentDeclined, now)
	case RestaurantAccepted:
		// The restaurant knew the deadline. The order is about to expire.
		if !now.Before(o.Deadline) {
			return nil, fmt.Errorf("%w: accepted after the deadline", ErrUnexpectedReply)
		}
		events, err := o.advance(StatusPreparing, now, DeliveryRequested{
			RestaurantID: o.RestaurantID,
			Pickup:       o.Pickup,
			Dropoff:      o.Dropoff,
		})
		o.Deadline = now.Add(timeouts.Delivery)
		return events, err
	case RestaurantRejected:
		return o.stop(StatusRefunding, ReasonRestaurantRejected, now)
	case DriverAssigned:
		return o.advance(StatusDriverAssigned, now)
	case NoDriverAvailable:
		return o.stop(StatusRefunding, ReasonNoDriverAvailable, now)
	case OrderPickedUp:
		return o.advance(StatusPickedUp, now)
	case OrderDelivered:
		return o.advance(StatusDelivered, now)
	case PaymentRefunded:
		return o.advance(StatusCancelled, now)
	default:
		return nil, fmt.Errorf("unknown reply %T", reply)
	}
}

func expectedIn(reply Reply) Status {
	switch reply.(type) {
	case PaymentApproved, PaymentDeclined:
		return StatusPendingPayment
	case RestaurantAccepted, RestaurantRejected:
		return StatusAwaitingRestaurant
	case DriverAssigned, NoDriverAvailable:
		return StatusPreparing
	case OrderPickedUp:
		return StatusDriverAssigned
	case OrderDelivered:
		return StatusPickedUp
	case PaymentRefunded:
		return StatusRefunding
	default:
		return ""
	}
}

// advance moves the order and asks for the next step.
func (o *Order) advance(to Status, now time.Time, commands ...Event) ([]Event, error) {
	events, err := o.moveTo(to, now)
	if err != nil {
		return nil, err
	}
	return append(events, commands...), nil
}

// Expire gives up on a step that got no reply before its deadline. A reply that
// arrives late, but before this, may still count.
func (o *Order) Expire(now time.Time) ([]Event, error) {
	if o.Deadline.IsZero() || now.Before(o.Deadline) {
		return nil, ErrNotExpired
	}
	switch o.Status {
	case StatusPendingPayment:
		return o.stop(StatusCancelled, ReasonPaymentTimeout, now)
	case StatusAwaitingRestaurant:
		return o.stop(StatusRefunding, ReasonRestaurantTimeout, now)
	case StatusPreparing:
		return o.stop(StatusRefunding, ReasonNoDriverAvailable, now)
	default:
		return nil, fmt.Errorf("no way to expire an order in status %q", o.Status)
	}
}
