// Package domain has what the customer can see of an order, and what of it is
// news to each client. It has no I/O.
package domain

import (
	"errors"
	"time"
)

// ErrNotFound also means that the order belongs to someone else.
var ErrNotFound = errors.New("order not found")

// Status has the names of the Order service.
type Status string

// The statuses with a meaning here.
const (
	StatusPickedUp  Status = "picked_up"
	StatusDelivered Status = "delivered"
	StatusCancelled Status = "cancelled"
)

// Point is a place on the map, in degrees.
type Point struct{ Latitude, Longitude float64 }

// Route is where the driver goes.
type Route struct{ Pickup, Dropoff Point }

// State is what the customer can see of an order.
type State struct {
	Status       Status
	CancelReason string
	Route        *Route // nil until the restaurant accepts the order
	Nearby       bool   // the driver is about to arrive
	UpdatedAt    time.Time
}

// Final reports whether nothing else will happen to the order.
func (s State) Final() bool { return s.Status == StatusDelivered || s.Status == StatusCancelled }

// StatusChange is a transition decided by the Order service. Previous is empty
// when the order has just been created.
type StatusChange struct {
	CustomerID        string
	Previous, Current Status
	CancelReason      string
}
