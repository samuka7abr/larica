// Package realtime knows the current state of the recent orders and tells it to
// whoever is watching. Everything is in memory, refilled from Kafka at the
// start. It has no I/O.
package realtime

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	// Window is how far back the state is refilled. An order that does not
	// change for that long is forgotten, as if the instance had restarted.
	Window = 24 * time.Hour

	finishedRetention = time.Hour
	cleanupInterval   = time.Minute

	// queueSize holds every change that an order goes through.
	queueSize = 8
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

type order struct {
	customerID string
	state      State // without a status until the first change arrives
	nearby     bool
	touched    time.Time
	watches    map[*Watch]struct{}
}

// Orders is safe for concurrent use.
type Orders struct {
	now    func() time.Time
	mu     sync.Mutex
	orders map[uuid.UUID]*order
}

// NewOrders starts without any order.
func NewOrders(now func() time.Time) *Orders {
	return &Orders{now: now, orders: map[uuid.UUID]*order{}}
}

// ChangeStatus ignores a change that does not start from the known status: it
// is old or repeated. The first change seen of an order is always accepted.
func (o *Orders) ChangeStatus(id uuid.UUID, at time.Time, change StatusChange) {
	o.mu.Lock()
	defer o.mu.Unlock()
	order := o.get(id, at)
	if known := order.state.Status; known != "" && known != change.Previous {
		return
	}
	order.customerID = change.CustomerID
	order.state.Status, order.state.CancelReason, order.state.UpdatedAt = change.Current, change.CancelReason, at
	order.tell()
}

// SetRoute does not tell anyone: the next status takes it along.
func (o *Orders) SetRoute(id uuid.UUID, at time.Time, route Route) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.get(id, at).state.Route = &route
}

// DriverNearby may arrive before the status picked_up, which comes from another
// topic. Then it waits for it.
func (o *Orders) DriverNearby(id uuid.UUID, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	order := o.get(id, at)
	if order.nearby {
		return
	}
	order.nearby = true
	if order.state.Status == StatusPickedUp {
		order.tell()
	}
}

// get must be called with the lock.
func (o *Orders) get(id uuid.UUID, at time.Time) *order {
	known, ok := o.orders[id]
	if !ok {
		known = &order{watches: map[*Watch]struct{}{}}
		o.orders[id] = known
	}
	if at.After(known.touched) {
		known.touched = at
	}
	return known
}

func (o *order) snapshot() State {
	state := o.state
	state.Nearby = o.nearby && state.Status == StatusPickedUp
	return state
}

// tell never waits: whoever has a full queue is dropped.
func (o *order) tell() {
	state := o.snapshot()
	for watch := range o.watches {
		select {
		case watch.states <- state:
		default:
			delete(o.watches, watch)
			close(watch.states)
		}
	}
}

// Watch follows one order.
type Watch struct {
	orders *Orders
	order  *order
	states chan State
}

// Watch starts with the current state. The watch must be closed.
func (o *Orders) Watch(customerID string, id uuid.UUID) (*Watch, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	order, ok := o.orders[id]
	if !ok || order.state.Status == "" || order.customerID != customerID {
		return nil, ErrNotFound
	}
	watch := &Watch{orders: o, order: order, states: make(chan State, queueSize)}
	watch.states <- order.snapshot()
	order.watches[watch] = struct{}{}
	return watch, nil
}

// States gets every new state. It is closed if the reader is too slow.
func (w *Watch) States() <-chan State { return w.states }

// Close stops following the order.
func (w *Watch) Close() {
	w.orders.mu.Lock()
	defer w.orders.mu.Unlock()
	delete(w.order.watches, w)
}

// RunCleanup forgets old orders until ctx is done.
func (o *Orders) RunCleanup(ctx context.Context) error {
	tick := time.NewTicker(cleanupInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			o.forget()
		}
	}
}

func (o *Orders) forget() {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.now()
	for id, order := range o.orders {
		retention := Window
		if order.state.Final() {
			retention = finishedRetention
		}
		if len(order.watches) == 0 && now.Sub(order.touched) > retention {
			delete(o.orders, id)
		}
	}
}
