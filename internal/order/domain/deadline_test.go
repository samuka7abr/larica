package domain_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/order/domain"
)

func TestOnlyPaymentRestaurantAndDeliveryHaveDeadlines(t *testing.T) {
	want := map[domain.Status]time.Time{
		domain.StatusPendingPayment:     now.Add(timeouts.Payment),
		domain.StatusAwaitingRestaurant: now.Add(timeouts.Restaurant),
		domain.StatusPreparing:          now.Add(timeouts.Delivery),
	}
	for _, status := range domain.Statuses() {
		if got := inStatus(t, status).Deadline; !got.Equal(want[status]) {
			t.Errorf("%s: got deadline %s, want %s", status, got, want[status])
		}
	}
}

func TestExpire(t *testing.T) {
	tests := map[domain.Status]struct {
		to     domain.Status
		reason domain.CancelReason
		refund bool
	}{
		domain.StatusPendingPayment:     {domain.StatusCancelled, domain.ReasonPaymentTimeout, false},
		domain.StatusAwaitingRestaurant: {domain.StatusRefunding, domain.ReasonRestaurantTimeout, true},
		domain.StatusPreparing:          {domain.StatusRefunding, domain.ReasonNoDriverAvailable, true},
	}
	for _, status := range domain.Statuses() {
		t.Run(string(status), func(t *testing.T) {
			o := inStatus(t, status)
			tt, expires := tests[status]
			if !expires {
				if _, err := o.Expire(now.Add(24 * time.Hour)); !errors.Is(err, domain.ErrNotExpired) {
					t.Fatalf("got %v", err)
				}
				return
			}
			deadline := o.Deadline
			if _, err := o.Expire(deadline.Add(-time.Microsecond)); !errors.Is(err, domain.ErrNotExpired) {
				t.Fatalf("expired early: %v", err)
			}
			events, err := o.Expire(deadline)
			if err != nil || o.Status != tt.to || o.CancelReason != tt.reason || !o.Deadline.IsZero() {
				t.Fatalf("got %s (%s), %v", o.Status, o.CancelReason, err)
			}
			want := []domain.Event{domain.StatusChanged{CustomerID: "customer-1", Previous: status, Current: tt.to, Reason: tt.reason}}
			if tt.refund {
				want = append(want, domain.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: tt.reason})
			}
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("got events %+v", events)
			}
		})
	}
}

func TestApprovalAfterCancellationIsRefunded(t *testing.T) {
	o := inStatus(t, domain.StatusPendingPayment)
	if _, err := o.CancelByCustomer(now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)

	events, err := o.Handle(domain.PaymentApproved{PaymentID: "late"}, timeouts, later)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Event{domain.RefundRequested{PaymentID: "late", AmountCents: 5880, Reason: domain.ReasonCustomerRequest}}
	if o.Status != domain.StatusCancelled || o.PaymentID != "late" || !o.UpdatedAt.Equal(later) || !reflect.DeepEqual(events, want) {
		t.Fatalf("got %+v and events %+v", o, events)
	}

	// Neither a repeated approval nor the refund itself changes anything else.
	for _, reply := range []domain.Reply{domain.PaymentApproved{PaymentID: "late"}, domain.PaymentRefunded{}} {
		if events, err := o.Handle(reply, timeouts, later); !errors.Is(err, domain.ErrUnexpectedReply) || events != nil {
			t.Fatalf("%T: got %v and events %+v", reply, err, events)
		}
	}
}

func TestAcceptanceAfterTheDeadlineIsIgnored(t *testing.T) {
	o := inStatus(t, domain.StatusAwaitingRestaurant)
	if _, err := o.Handle(domain.RestaurantAccepted{}, timeouts, o.Deadline); !errors.Is(err, domain.ErrUnexpectedReply) {
		t.Fatalf("got %v", err)
	}
	if o.Status != domain.StatusAwaitingRestaurant {
		t.Fatalf("order is %s", o.Status)
	}
	if _, err := o.Handle(domain.RestaurantAccepted{}, timeouts, o.Deadline.Add(-time.Microsecond)); err != nil {
		t.Fatalf("refused in time: %v", err)
	}
}

// Unlike the restaurant, Delivery is not told this deadline. Until the order is
// expired, a driver is still better than a refund.
func TestDriverAssignedAfterTheDeadlineIsAccepted(t *testing.T) {
	o := inStatus(t, domain.StatusPreparing)
	if _, err := o.Handle(domain.DriverAssigned{}, timeouts, o.Deadline.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if o.Status != domain.StatusDriverAssigned || !o.Deadline.IsZero() {
		t.Fatalf("order is %s, deadline %s", o.Status, o.Deadline)
	}
}
