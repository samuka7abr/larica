// Package fuzz_test looks for inputs that break a rule of the system. It needs
// no Docker: see "make fuzz".
package fuzz_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order/domain"
)

var timeouts = domain.Timeouts{Payment: 2 * time.Minute, Restaurant: 5 * time.Minute, Delivery: 10 * time.Minute}

// The actions on an order: every reply of the other services, the cancellation
// by the customer and the expiration of a deadline. The nil reply stands for
// the last two, told apart by their index.
var replies = []domain.Reply{
	domain.PaymentApproved{PaymentID: "payment-1"},
	domain.PaymentDeclined{},
	domain.RestaurantAccepted{},
	domain.RestaurantRejected{},
	domain.DriverAssigned{},
	domain.NoDriverAvailable{},
	domain.OrderPickedUp{},
	domain.OrderDelivered{},
	domain.PaymentRefunded{},
}

const (
	approved = byte(iota)
	declined
	accepted
	rejected
	assigned
	noDriver
	pickedUp
	delivered
	refunded
	cancel
	expire
	actions
)

// Time that passes before an action. The low part of a byte is the action, the
// high part one of these.
var waits = []time.Duration{0, time.Second, time.Minute, 3 * time.Minute, 6 * time.Minute, 11 * time.Minute}

func after(wait int, action byte) byte { return byte(wait)*actions + action }

// FuzzSaga gives an order replies, cancellations and expirations in any order
// and at any time, as a broker that repeats and delays messages could, and
// checks what must hold after each one.
func FuzzSaga(f *testing.F) {
	f.Add([]byte{approved, accepted, assigned, pickedUp, delivered})
	f.Add([]byte{declined, approved})
	f.Add([]byte{approved, rejected, refunded, refunded})
	f.Add([]byte{approved, accepted, noDriver, refunded})
	f.Add([]byte{cancel, approved, approved})
	f.Add([]byte{approved, cancel, accepted, refunded})
	f.Add([]byte{after(3, expire), approved, approved})
	f.Add([]byte{approved, after(4, accepted), after(0, expire)})
	f.Add([]byte{approved, accepted, after(5, expire), assigned})

	f.Fuzz(func(t *testing.T, script []byte) {
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		o, events, err := domain.New(domain.Draft{
			ID: uuid.UUID{1}, CustomerID: "customer-1", RestaurantID: "restaurant-1",
			Dropoff: domain.Address{Text: "Rua Augusta, 100", Location: domain.Location{Latitude: -23.55, Longitude: -46.66}},
			Items:   []domain.Item{{MenuItemID: "burger", Name: "Burger", Quantity: 2, UnitPriceCents: 2500}},
		}, timeouts, now)
		if err != nil {
			t.Fatal(err)
		}
		c := &checker{t: t, total: o.TotalCents}
		c.check(domain.Order{}, o, events)

		for _, b := range script {
			now = now.Add(waits[int(b/actions)%len(waits)])
			c.act(o, b%actions, now)
		}

		// No order is left stuck: the deadlines and the replies that each
		// status still waits for take it to the end.
		for range 4 {
			if o.Status.Final() {
				return
			}
			now = now.Add(time.Hour)
			switch o.Status {
			case domain.StatusDriverAssigned:
				c.act(o, pickedUp, now)
			case domain.StatusPickedUp:
				c.act(o, delivered, now)
			case domain.StatusRefunding:
				c.act(o, refunded, now)
			default:
				c.act(o, expire, now)
			}
		}
		if !o.Status.Final() {
			t.Fatalf("the order is stuck in %s", o.Status)
		}
	})
}

type checker struct {
	t       *testing.T
	total   int64
	refunds int
}

// act applies one action and checks its result.
func (c *checker) act(o *domain.Order, action byte, now time.Time) {
	c.t.Helper()
	before := *o
	var (
		events  []domain.Event
		err     error
		refusal error // the only error that the action may return
	)
	switch action {
	case cancel:
		events, err, refusal = call(o.CancelByCustomer(now)).with(domain.ErrNotCancellable)
	case expire:
		events, err, refusal = call(o.Expire(now)).with(domain.ErrNotExpired)
	default:
		events, err, refusal = call(o.Handle(replies[action], timeouts, now)).with(domain.ErrUnexpectedReply)
	}
	if err != nil {
		// Any other error would make the consumer retry the event forever.
		if !errors.Is(err, refusal) {
			c.t.Fatalf("action %d in %s: %v", action, before.Status, err)
		}
		if len(events) != 0 || !reflect.DeepEqual(before, *o) {
			c.t.Fatalf("action %d was refused in %s but changed the order: %+v, %v", action, before.Status, *o, events)
		}
		return
	}
	if before.Status == domain.StatusDelivered {
		c.t.Fatalf("action %d was accepted by a delivered order", action)
	}
	if before.Status == domain.StatusCancelled && o.Status != domain.StatusCancelled {
		c.t.Fatalf("a cancelled order went to %s", o.Status)
	}
	if before.PaymentID != "" && o.PaymentID != before.PaymentID {
		c.t.Fatalf("the payment changed from %q to %q", before.PaymentID, o.PaymentID)
	}
	c.check(before, o, events)

	// The same message delivered again changes nothing.
	if int(action) < len(replies) {
		repeated := *o
		if _, err := repeated.Handle(replies[action], timeouts, now); !errors.Is(err, domain.ErrUnexpectedReply) {
			c.t.Fatalf("%T counted twice in %s: %v", replies[action], o.Status, err)
		}
	}
}

type result struct {
	events []domain.Event
	err    error
}

func call(events []domain.Event, err error) result { return result{events, err} }

func (r result) with(refusal error) ([]domain.Event, error, error) { return r.events, r.err, refusal }

// check verifies an order after a change, and the events of that change.
func (c *checker) check(before domain.Order, o *domain.Order, events []domain.Event) {
	c.t.Helper()
	changes := 0
	for _, event := range events {
		switch e := event.(type) {
		case domain.StatusChanged:
			changes++
			if e.Previous != before.Status || e.Current != o.Status || e.Reason != o.CancelReason {
				c.t.Fatalf("announced %+v, but the order went from %s to %s", e, before.Status, o.Status)
			}
			if before.Status != "" {
				if err := before.Status.CheckTransition(o.Status); err != nil {
					c.t.Fatal(err)
				}
			}
		case domain.PaymentRequested:
			if before.Status != "" || e.AmountCents != c.total {
				c.t.Fatalf("charged %d in %s", e.AmountCents, before.Status)
			}
		case domain.ApprovalRequested:
			c.entered(before, o, domain.StatusAwaitingRestaurant, e)
		case domain.DeliveryRequested:
			c.entered(before, o, domain.StatusPreparing, e)
		case domain.RefundRequested:
			c.refunds++
			if e.PaymentID != o.PaymentID || e.AmountCents != c.total || e.Reason != o.CancelReason {
				c.t.Fatalf("got refund %+v of the order %+v", e, *o)
			}
		default:
			c.t.Fatalf("unknown event %T", event)
		}
	}
	if changed := before.Status != o.Status; changed && changes != 1 || !changed && changes != 0 {
		c.t.Fatalf("%d announcements from %s to %s", changes, before.Status, o.Status)
	}

	if o.TotalCents != c.total {
		c.t.Fatalf("the total changed to %d", o.TotalCents)
	}
	stopped := o.Status == domain.StatusRefunding || o.Status == domain.StatusCancelled
	if stopped != (o.CancelReason != "") {
		c.t.Fatalf("%s has the reason %q", o.Status, o.CancelReason)
	}
	waiting := o.Status == domain.StatusPendingPayment || o.Status == domain.StatusAwaitingRestaurant || o.Status == domain.StatusPreparing
	if waiting == o.Deadline.IsZero() {
		c.t.Fatalf("%s has the deadline %v", o.Status, o.Deadline)
	}
	// Whoever paid and will not get the food is refunded exactly once, and
	// nobody else is.
	want := 0
	if stopped && o.PaymentID != "" {
		want = 1
	}
	if c.refunds != want {
		c.t.Fatalf("%d refunds of an order %s with payment %q, want %d", c.refunds, o.Status, o.PaymentID, want)
	}
}

// entered checks that a command comes with the step that it belongs to.
func (c *checker) entered(before domain.Order, o *domain.Order, status domain.Status, command domain.Event) {
	c.t.Helper()
	if before.Status == status || o.Status != status {
		c.t.Fatalf("got %T from %s to %s", command, before.Status, o.Status)
	}
}
