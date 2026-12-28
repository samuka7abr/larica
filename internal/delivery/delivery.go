// Package delivery holds the domain of the Delivery service. It has no I/O,
// except in the stub, which leaves in task 10 of M3.
package delivery

import (
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Status is the situation of a delivery.
type Status string

// The happy path goes from searching to completed. The last three are final.
const (
	StatusSearching Status = "searching"
	StatusAssigned  Status = "assigned"
	StatusPickedUp  Status = "picked_up"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

var (
	// ErrNotFound means that there is no such delivery, or that it never
	// belonged to the driver who asks.
	ErrNotFound = errors.New("delivery not found")
	// ErrWrongStatus means that the delivery has already gone another way.
	ErrWrongStatus = errors.New("delivery is not in the right status")
	// ErrDriverUnavailable means that another driver has to be tried.
	ErrDriverUnavailable = errors.New("driver cannot take this delivery")
	// ErrNotExpired means that the current step still has time, or no deadline.
	ErrNotExpired = errors.New("delivery has not expired")
)

// Timeouts limits how long a delivery waits for a driver, and for the pickup.
type Timeouts struct {
	Search time.Duration
	Pickup time.Duration
}

// Location is a point on the map, in degrees.
type Location struct {
	Latitude, Longitude float64
}

// Valid is false also for NaN.
func (l Location) Valid() bool {
	return l.Latitude >= -90 && l.Latitude <= 90 && l.Longitude >= -180 && l.Longitude <= 180
}

// Address is where the order is delivered.
type Address struct {
	Text     string
	Location Location
}

// Trace is the W3C Trace Context of the order. Most events of a delivery are
// not born in a consumer, so it has to be stored.
type Trace struct {
	Parent, State string
}

// Request is what Order asks for.
type Request struct {
	OrderID     uuid.UUID
	Pickup      Location
	Dropoff     Address
	RequestedAt time.Time
	Trace       Trace
}

// Delivery is the only one of its order. Change its status only through its
// methods, which return the event to publish, or nil if there is none.
type Delivery struct {
	Request
	ID     uuid.UUID
	Status Status
	// DriverID stays after the end of the delivery. It is empty while searching.
	DriverID string
	// FormerDrivers did not pick up in time. The current driver is never here,
	// even if they had it before.
	FormerDrivers []string
	// Deadline is when the search gives up or, once assigned, when the driver
	// is replaced. It is zero if the current step does not expire.
	Deadline time.Time
	// NextAttempt is when to look for a driver again. Only while searching.
	NextAttempt time.Time
	// NearbyAt is when the driver, already with the order, got close.
	NearbyAt  time.Time
	UpdatedAt time.Time
}

// New creates a delivery that needs a driver. The search counts from the
// request, however late it arrives.
func New(id uuid.UUID, request Request, timeouts Timeouts, now time.Time) Delivery {
	return Delivery{
		Request:     request,
		ID:          id,
		Status:      StatusSearching,
		Deadline:    request.RequestedAt.Add(timeouts.Search),
		NextAttempt: now,
		UpdatedAt:   now,
	}
}

// Active tells if a driver is busy with the delivery.
func (d *Delivery) Active() bool { return d.Status == StatusAssigned || d.Status == StatusPickedUp }

// Rank sorts the drivers by preference, given the nearest first. Those who have
// already lost this delivery are the last option, but better than none.
func (d *Delivery) Rank(nearest []string) []string {
	var ranked, former []string
	for _, driver := range nearest {
		if slices.Contains(d.FormerDrivers, driver) {
			former = append(former, driver)
		} else {
			ranked = append(ranked, driver)
		}
	}
	return append(ranked, former...)
}

// Assign gives the delivery to a driver. The caller has to make sure that the
// driver is free.
func (d *Delivery) Assign(driverID string, timeouts Timeouts, now time.Time) (Event, error) {
	if d.Status != StatusSearching {
		return nil, ErrWrongStatus
	}
	if driverID == "" {
		return nil, ErrDriverUnavailable
	}
	d.DriverID = driverID
	d.FormerDrivers = slices.DeleteFunc(slices.Clone(d.FormerDrivers), func(former string) bool { return former == driverID })
	d.moveTo(StatusAssigned, now)
	d.Deadline = now.Add(timeouts.Pickup)
	return Assigned{DriverID: driverID}, nil
}

// ConfirmPickup means that the driver has the order. It can be repeated, even
// after the end.
func (d *Delivery) ConfirmPickup(driverID string, now time.Time) (Event, error) {
	if err := d.belongsTo(driverID); err != nil {
		return nil, err
	}
	switch d.Status {
	case StatusAssigned:
		d.moveTo(StatusPickedUp, now)
		return PickedUp{}, nil
	case StatusPickedUp, StatusCompleted:
		return nil, nil
	default:
		return nil, ErrWrongStatus
	}
}

// ConfirmDelivery means that the customer has the order. It can be repeated.
func (d *Delivery) ConfirmDelivery(driverID string, now time.Time) (Event, error) {
	if err := d.belongsTo(driverID); err != nil {
		return nil, err
	}
	switch d.Status {
	case StatusPickedUp:
		d.moveTo(StatusCompleted, now)
		return Completed{}, nil
	case StatusCompleted:
		return nil, nil
	default:
		return nil, ErrWrongStatus
	}
}

// belongsTo hides from a driver the deliveries of others. Whoever lost this one
// already knows that it exists.
func (d *Delivery) belongsTo(driverID string) error {
	switch {
	case driverID != "" && driverID == d.DriverID:
		return nil
	case slices.Contains(d.FormerDrivers, driverID):
		return ErrWrongStatus
	default:
		return ErrNotFound
	}
}

// Arrive means that the driver, with the order, got close to the customer. Only
// the first time counts.
func (d *Delivery) Arrive(now time.Time) (Event, error) {
	if d.Status != StatusPickedUp {
		return nil, ErrWrongStatus
	}
	if !d.NearbyAt.IsZero() {
		return nil, nil
	}
	d.NearbyAt, d.UpdatedAt = now, now
	return DriverNearby{}, nil
}

// GiveUp ends a search that took too long.
func (d *Delivery) GiveUp(now time.Time) (Event, error) {
	if err := d.expired(StatusSearching, now); err != nil {
		return nil, err
	}
	d.moveTo(StatusFailed, now)
	return NoDriverAvailable{}, nil
}

// TakeBack looks for another driver when the current one did not pick up in
// time. This search has no deadline: Order can no longer give up.
func (d *Delivery) TakeBack(now time.Time) (Event, error) {
	if err := d.expired(StatusAssigned, now); err != nil {
		return nil, err
	}
	d.FormerDrivers = append(slices.Clone(d.FormerDrivers), d.DriverID)
	d.DriverID = ""
	d.moveTo(StatusSearching, now)
	d.NextAttempt = now
	return nil, nil
}

// Cancel stops a delivery at any point before its end. No event tells it,
// because the news came from Order.
func (d *Delivery) Cancel(now time.Time) (Event, error) {
	if d.Status != StatusSearching && !d.Active() {
		return nil, ErrWrongStatus
	}
	d.moveTo(StatusCancelled, now)
	return nil, nil
}

func (d *Delivery) expired(waiting Status, now time.Time) error {
	if d.Status != waiting {
		return ErrWrongStatus
	}
	if d.Deadline.IsZero() || now.Before(d.Deadline) {
		return ErrNotExpired
	}
	return nil
}

func (d *Delivery) moveTo(to Status, now time.Time) {
	d.Status, d.UpdatedAt = to, now
	d.Deadline, d.NextAttempt = time.Time{}, time.Time{}
}

// Event is something the Delivery service tells the others.
type Event interface{ event() }

type (
	// Assigned means that a driver is on the way to the restaurant.
	Assigned struct{ DriverID string }
	// NoDriverAvailable means that the search gave up.
	NoDriverAvailable struct{}
	// PickedUp means that the driver has the order.
	PickedUp struct{}
	// DriverNearby means that the driver is about to arrive.
	DriverNearby struct{}
	// Completed means that the customer has the order.
	Completed struct{}
)

func (Assigned) event()          {}
func (NoDriverAvailable) event() {}
func (PickedUp) event()          {}
func (DriverNearby) event()      {}
func (Completed) event()         {}
