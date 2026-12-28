package order_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/order"
)

var timeouts = order.Timeouts{Payment: 2 * time.Minute, Restaurant: 5 * time.Minute, Delivery: 10 * time.Minute}

// inStatus returns an order that got to the status by the shortest path.
func inStatus(t *testing.T, status order.Status) *order.Order {
	t.Helper()
	paths := map[order.Status][]order.Reply{
		order.StatusPendingPayment:     {},
		order.StatusAwaitingRestaurant: {order.PaymentApproved{PaymentID: "payment-1"}},
		order.StatusPreparing:          {order.PaymentApproved{PaymentID: "payment-1"}, order.RestaurantAccepted{}},
		order.StatusDriverAssigned:     {order.PaymentApproved{PaymentID: "payment-1"}, order.RestaurantAccepted{}, order.DriverAssigned{}},
		order.StatusPickedUp:           {order.PaymentApproved{PaymentID: "payment-1"}, order.RestaurantAccepted{}, order.DriverAssigned{}, order.OrderPickedUp{}},
		order.StatusDelivered:          {order.PaymentApproved{PaymentID: "payment-1"}, order.RestaurantAccepted{}, order.DriverAssigned{}, order.OrderPickedUp{}, order.OrderDelivered{}},
		order.StatusRefunding:          {order.PaymentApproved{PaymentID: "payment-1"}, order.RestaurantRejected{}},
		order.StatusCancelled:          {order.PaymentApproved{PaymentID: "payment-1"}, order.RestaurantRejected{}, order.PaymentRefunded{}},
	}
	o, _, err := order.New(draft(), timeouts, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, reply := range paths[status] {
		if _, err := o.Handle(reply, timeouts, now); err != nil {
			t.Fatal(err)
		}
	}
	if o.Status != status {
		t.Fatalf("got to %s, want %s", o.Status, status)
	}
	return o
}

// steps has the only status in which each reply is expected.
var steps = []struct {
	reply    order.Reply
	from, to order.Status
	reason   order.CancelReason
	command  order.Event
}{
	{
		reply: order.PaymentApproved{PaymentID: "payment-1"},
		from:  order.StatusPendingPayment, to: order.StatusAwaitingRestaurant,
		command: order.ApprovalRequested{RestaurantID: "restaurant-1", Items: draft().Items, ExpiresAt: now.Add(6 * time.Minute)},
	},
	{
		reply: order.PaymentDeclined{},
		from:  order.StatusPendingPayment, to: order.StatusCancelled, reason: order.ReasonPaymentDeclined,
	},
	{
		reply: order.RestaurantAccepted{},
		from:  order.StatusAwaitingRestaurant, to: order.StatusPreparing,
		command: order.DeliveryRequested{RestaurantID: "restaurant-1", Pickup: draft().Pickup, Dropoff: draft().Dropoff},
	},
	{
		reply: order.RestaurantRejected{},
		from:  order.StatusAwaitingRestaurant, to: order.StatusRefunding, reason: order.ReasonRestaurantRejected,
		command: order.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: order.ReasonRestaurantRejected},
	},
	{reply: order.DriverAssigned{}, from: order.StatusPreparing, to: order.StatusDriverAssigned},
	{
		reply: order.NoDriverAvailable{},
		from:  order.StatusPreparing, to: order.StatusRefunding, reason: order.ReasonNoDriverAvailable,
		command: order.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: order.ReasonNoDriverAvailable},
	},
	{reply: order.OrderPickedUp{}, from: order.StatusDriverAssigned, to: order.StatusPickedUp},
	{reply: order.OrderDelivered{}, from: order.StatusPickedUp, to: order.StatusDelivered},
	{
		reply: order.PaymentRefunded{},
		from:  order.StatusRefunding, to: order.StatusCancelled, reason: order.ReasonRestaurantRejected,
	},
}

func TestSagaSteps(t *testing.T) {
	for _, step := range steps {
		t.Run(fmt.Sprintf("%T", step.reply), func(t *testing.T) {
			o, later := inStatus(t, step.from), now.Add(time.Minute)
			events, err := o.Handle(step.reply, timeouts, later)
			if err != nil {
				t.Fatal(err)
			}
			if o.Status != step.to || o.CancelReason != step.reason || !o.UpdatedAt.Equal(later) {
				t.Fatalf("got %s, reason %q, at %s", o.Status, o.CancelReason, o.UpdatedAt)
			}
			want := []order.Event{order.StatusChanged{CustomerID: "customer-1", Previous: step.from, Current: step.to, Reason: step.reason}}
			if step.command != nil {
				want = append(want, step.command)
			}
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("got events %+v, want %+v", events, want)
			}
		})
	}
}

// A late or repeated reply must not move the order, even when the transition
// itself is in the diagram.
func TestUnexpectedRepliesChangeNothing(t *testing.T) {
	for _, step := range steps {
		for _, status := range order.Statuses() {
			if status == step.from {
				continue
			}
			t.Run(fmt.Sprintf("%T in %s", step.reply, status), func(t *testing.T) {
				o := inStatus(t, status)
				before := *o
				events, err := o.Handle(step.reply, timeouts, now.Add(time.Minute))
				if !errors.Is(err, order.ErrUnexpectedReply) || events != nil {
					t.Fatalf("got %v and events %+v", err, events)
				}
				if !reflect.DeepEqual(*o, before) {
					t.Fatalf("order changed to %+v", *o)
				}
			})
		}
	}
}
