package domain_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/order/domain"
)

var timeouts = domain.Timeouts{Payment: 2 * time.Minute, Restaurant: 5 * time.Minute, Delivery: 10 * time.Minute}

// inStatus returns an order that got to the status by the shortest path.
func inStatus(t *testing.T, status domain.Status) *domain.Order {
	t.Helper()
	paths := map[domain.Status][]domain.Reply{
		domain.StatusPendingPayment:     {},
		domain.StatusAwaitingRestaurant: {domain.PaymentApproved{PaymentID: "payment-1"}},
		domain.StatusPreparing:          {domain.PaymentApproved{PaymentID: "payment-1"}, domain.RestaurantAccepted{}},
		domain.StatusDriverAssigned:     {domain.PaymentApproved{PaymentID: "payment-1"}, domain.RestaurantAccepted{}, domain.DriverAssigned{}},
		domain.StatusPickedUp:           {domain.PaymentApproved{PaymentID: "payment-1"}, domain.RestaurantAccepted{}, domain.DriverAssigned{}, domain.OrderPickedUp{}},
		domain.StatusDelivered:          {domain.PaymentApproved{PaymentID: "payment-1"}, domain.RestaurantAccepted{}, domain.DriverAssigned{}, domain.OrderPickedUp{}, domain.OrderDelivered{}},
		domain.StatusRefunding:          {domain.PaymentApproved{PaymentID: "payment-1"}, domain.RestaurantRejected{}},
		domain.StatusCancelled:          {domain.PaymentApproved{PaymentID: "payment-1"}, domain.RestaurantRejected{}, domain.PaymentRefunded{}},
	}
	o, _, err := domain.New(draft(), timeouts, now)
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
	reply    domain.Reply
	from, to domain.Status
	reason   domain.CancelReason
	command  domain.Event
}{
	{
		reply: domain.PaymentApproved{PaymentID: "payment-1"},
		from:  domain.StatusPendingPayment, to: domain.StatusAwaitingRestaurant,
		command: domain.ApprovalRequested{RestaurantID: "restaurant-1", Items: draft().Items, ExpiresAt: now.Add(6 * time.Minute)},
	},
	{
		reply: domain.PaymentDeclined{},
		from:  domain.StatusPendingPayment, to: domain.StatusCancelled, reason: domain.ReasonPaymentDeclined,
	},
	{
		reply: domain.RestaurantAccepted{},
		from:  domain.StatusAwaitingRestaurant, to: domain.StatusPreparing,
		command: domain.DeliveryRequested{RestaurantID: "restaurant-1", Pickup: draft().Pickup, Dropoff: draft().Dropoff},
	},
	{
		reply: domain.RestaurantRejected{},
		from:  domain.StatusAwaitingRestaurant, to: domain.StatusRefunding, reason: domain.ReasonRestaurantRejected,
		command: domain.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: domain.ReasonRestaurantRejected},
	},
	{reply: domain.DriverAssigned{}, from: domain.StatusPreparing, to: domain.StatusDriverAssigned},
	{
		reply: domain.NoDriverAvailable{},
		from:  domain.StatusPreparing, to: domain.StatusRefunding, reason: domain.ReasonNoDriverAvailable,
		command: domain.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: domain.ReasonNoDriverAvailable},
	},
	{reply: domain.OrderPickedUp{}, from: domain.StatusDriverAssigned, to: domain.StatusPickedUp},
	{reply: domain.OrderDelivered{}, from: domain.StatusPickedUp, to: domain.StatusDelivered},
	{
		reply: domain.PaymentRefunded{},
		from:  domain.StatusRefunding, to: domain.StatusCancelled, reason: domain.ReasonRestaurantRejected,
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
			want := []domain.Event{domain.StatusChanged{CustomerID: "customer-1", Previous: step.from, Current: step.to, Reason: step.reason}}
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
		for _, status := range domain.Statuses() {
			if status == step.from {
				continue
			}
			t.Run(fmt.Sprintf("%T in %s", step.reply, status), func(t *testing.T) {
				o := inStatus(t, status)
				before := *o
				events, err := o.Handle(step.reply, timeouts, now.Add(time.Minute))
				if !errors.Is(err, domain.ErrUnexpectedReply) || events != nil {
					t.Fatalf("got %v and events %+v", err, events)
				}
				if !reflect.DeepEqual(*o, before) {
					t.Fatalf("order changed to %+v", *o)
				}
			})
		}
	}
}
