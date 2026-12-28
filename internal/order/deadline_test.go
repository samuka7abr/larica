package order_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/order"
)

func TestOnlyPaymentRestaurantAndDeliveryHaveDeadlines(t *testing.T) {
	want := map[order.Status]time.Time{
		order.StatusPendingPayment:     now.Add(timeouts.Payment),
		order.StatusAwaitingRestaurant: now.Add(timeouts.Restaurant),
		order.StatusPreparing:          now.Add(timeouts.Delivery),
	}
	for _, status := range order.Statuses() {
		if got := inStatus(t, status).Deadline; !got.Equal(want[status]) {
			t.Errorf("%s: got deadline %s, want %s", status, got, want[status])
		}
	}
}

func TestExpire(t *testing.T) {
	tests := map[order.Status]struct {
		to     order.Status
		reason order.CancelReason
		refund bool
	}{
		order.StatusPendingPayment:     {order.StatusCancelled, order.ReasonPaymentTimeout, false},
		order.StatusAwaitingRestaurant: {order.StatusRefunding, order.ReasonRestaurantTimeout, true},
		order.StatusPreparing:          {order.StatusRefunding, order.ReasonNoDriverAvailable, true},
	}
	for _, status := range order.Statuses() {
		t.Run(string(status), func(t *testing.T) {
			o := inStatus(t, status)
			tt, expires := tests[status]
			if !expires {
				if _, err := o.Expire(now.Add(24 * time.Hour)); !errors.Is(err, order.ErrNotExpired) {
					t.Fatalf("got %v", err)
				}
				return
			}
			deadline := o.Deadline
			if _, err := o.Expire(deadline.Add(-time.Microsecond)); !errors.Is(err, order.ErrNotExpired) {
				t.Fatalf("expired early: %v", err)
			}
			events, err := o.Expire(deadline)
			if err != nil || o.Status != tt.to || o.CancelReason != tt.reason || !o.Deadline.IsZero() {
				t.Fatalf("got %s (%s), %v", o.Status, o.CancelReason, err)
			}
			want := []order.Event{order.StatusChanged{CustomerID: "customer-1", Previous: status, Current: tt.to, Reason: tt.reason}}
			if tt.refund {
				want = append(want, order.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: tt.reason})
			}
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("got events %+v", events)
			}
		})
	}
}

func TestApprovalAfterCancellationIsRefunded(t *testing.T) {
	o := inStatus(t, order.StatusPendingPayment)
	if _, err := o.CancelByCustomer(now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)

	events, err := o.Handle(order.PaymentApproved{PaymentID: "late"}, timeouts, later)
	if err != nil {
		t.Fatal(err)
	}
	want := []order.Event{order.RefundRequested{PaymentID: "late", AmountCents: 5880, Reason: order.ReasonCustomerRequest}}
	if o.Status != order.StatusCancelled || o.PaymentID != "late" || !o.UpdatedAt.Equal(later) || !reflect.DeepEqual(events, want) {
		t.Fatalf("got %+v and events %+v", o, events)
	}

	// Neither a repeated approval nor the refund itself changes anything else.
	for _, reply := range []order.Reply{order.PaymentApproved{PaymentID: "late"}, order.PaymentRefunded{}} {
		if events, err := o.Handle(reply, timeouts, later); !errors.Is(err, order.ErrUnexpectedReply) || events != nil {
			t.Fatalf("%T: got %v and events %+v", reply, err, events)
		}
	}
}

func TestAcceptanceAfterTheDeadlineIsIgnored(t *testing.T) {
	o := inStatus(t, order.StatusAwaitingRestaurant)
	if _, err := o.Handle(order.RestaurantAccepted{}, timeouts, o.Deadline); !errors.Is(err, order.ErrUnexpectedReply) {
		t.Fatalf("got %v", err)
	}
	if o.Status != order.StatusAwaitingRestaurant {
		t.Fatalf("order is %s", o.Status)
	}
	if _, err := o.Handle(order.RestaurantAccepted{}, timeouts, o.Deadline.Add(-time.Microsecond)); err != nil {
		t.Fatalf("refused in time: %v", err)
	}
}

// Unlike the restaurant, Delivery is not told this deadline. Until the order is
// expired, a driver is still better than a refund.
func TestDriverAssignedAfterTheDeadlineIsAccepted(t *testing.T) {
	o := inStatus(t, order.StatusPreparing)
	if _, err := o.Handle(order.DriverAssigned{}, timeouts, o.Deadline.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if o.Status != order.StatusDriverAssigned || !o.Deadline.IsZero() {
		t.Fatalf("order is %s, deadline %s", o.Status, o.Deadline)
	}
}
