package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Limits that also keep the total far from overflowing.
const (
	maxItems         = 50
	maxQuantity      = 99
	maxAddressLength = 500
)

// CancelReason explains why an order was cancelled or is being refunded.
type CancelReason string

// Reasons for cancelling an order.
const (
	ReasonPaymentDeclined    CancelReason = "payment_declined"
	ReasonPaymentTimeout     CancelReason = "payment_timeout"
	ReasonCustomerRequest    CancelReason = "customer_request"
	ReasonRestaurantRejected CancelReason = "restaurant_rejected"
	ReasonRestaurantTimeout  CancelReason = "restaurant_timeout"
	ReasonNoDriverAvailable  CancelReason = "no_driver_available"
)

// Location is a point on the map, in degrees.
type Location struct {
	Latitude, Longitude float64
}

// Address is where the order is delivered.
type Address struct {
	Text     string
	Location Location
}

// Item is a line of the order. Name and price are a snapshot of the menu.
type Item struct {
	MenuItemID     string
	Name           string
	Quantity       int
	UnitPriceCents int64
}

// Draft has what is needed to create an order. Names and prices must come from
// the menu, never from the customer.
type Draft struct {
	ID           uuid.UUID
	CustomerID   string
	RestaurantID string
	Pickup       Location
	Dropoff      Address
	Items        []Item
}

// Order is the aggregate that drives the saga. Change its status only through
// its methods, which return the events to publish.
type Order struct {
	Draft
	Status       Status
	CancelReason CancelReason
	PaymentID    string
	TotalCents   int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
	// Deadline is when the current step expires. It is zero if it does not.
	Deadline time.Time
}

// ValidationError points to the invalid field of a new order.
type ValidationError struct {
	Field, Problem string
}

func (e *ValidationError) Error() string { return e.Field + " " + e.Problem }

// New creates an order that waits for its payment.
func New(d Draft, timeouts Timeouts, now time.Time) (*Order, []Event, error) {
	if err := d.validate(); err != nil {
		return nil, nil, err
	}
	o := &Order{Draft: d, Status: StatusPendingPayment, CreatedAt: now, UpdatedAt: now, Deadline: now.Add(timeouts.Payment)}
	for _, item := range d.Items {
		o.TotalCents += int64(item.Quantity) * item.UnitPriceCents
	}
	return o, []Event{
		StatusChanged{CustomerID: o.CustomerID, Current: o.Status},
		PaymentRequested{CustomerID: o.CustomerID, AmountCents: o.TotalCents},
	}, nil
}

func (d Draft) validate() error {
	invalid := func(field, problem string) error {
		return &ValidationError{Field: field, Problem: problem}
	}
	location := d.Dropoff.Location
	switch {
	case d.RestaurantID == "":
		return invalid("restaurant_id", "is required")
	case len(d.Items) == 0 || len(d.Items) > maxItems:
		return invalid("items", fmt.Sprintf("must have from 1 to %d entries", maxItems))
	case strings.TrimSpace(d.Dropoff.Text) == "" || len(d.Dropoff.Text) > maxAddressLength:
		return invalid("dropoff.address", fmt.Sprintf("must have from 1 to %d bytes", maxAddressLength))
	// The database cannot store either of them.
	case !utf8.ValidString(d.Dropoff.Text) || strings.ContainsRune(d.Dropoff.Text, 0):
		return invalid("dropoff.address", "must be text")
	// Negated so that NaN is refused too.
	case !(location.Latitude >= -90 && location.Latitude <= 90):
		return invalid("dropoff.latitude", "must be between -90 and 90")
	case !(location.Longitude >= -180 && location.Longitude <= 180):
		return invalid("dropoff.longitude", "must be between -180 and 180")
	}
	for i, item := range d.Items {
		if item.Quantity < 1 || item.Quantity > maxQuantity {
			return invalid(fmt.Sprintf("items[%d].quantity", i), fmt.Sprintf("must be between 1 and %d", maxQuantity))
		}
		if item.UnitPriceCents <= 0 {
			return invalid(fmt.Sprintf("items[%d].unit_price", i), "must be positive")
		}
	}
	return nil
}

// CancelByCustomer cancels the order, asking for a refund if it was paid.
func (o *Order) CancelByCustomer(now time.Time) ([]Event, error) {
	next, err := o.Status.CancelByCustomer()
	if err != nil {
		return nil, err
	}
	return o.stop(next, ReasonCustomerRequest, now)
}

// stop leaves the happy path, towards a refund or straight to cancelled.
func (o *Order) stop(to Status, reason CancelReason, now time.Time) ([]Event, error) {
	previous := o.CancelReason
	o.CancelReason = reason
	events, err := o.moveTo(to, now)
	if err != nil {
		o.CancelReason = previous
		return nil, err
	}
	if to == StatusRefunding {
		events = append(events, o.refund())
	}
	return events, nil
}

func (o *Order) refund() Event {
	return RefundRequested{PaymentID: o.PaymentID, AmountCents: o.TotalCents, Reason: o.CancelReason}
}

func (o *Order) moveTo(to Status, now time.Time) ([]Event, error) {
	if err := o.Status.CheckTransition(to); err != nil {
		return nil, err
	}
	changed := StatusChanged{CustomerID: o.CustomerID, Previous: o.Status, Current: to, Reason: o.CancelReason}
	o.Status, o.UpdatedAt, o.Deadline = to, now, time.Time{}
	return []Event{changed}, nil
}
