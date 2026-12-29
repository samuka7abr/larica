package notification

import (
	"strings"
	"testing"
)

func TestForStatus(t *testing.T) {
	cases := []struct {
		previous, current Status
		reason            Reason
		kind              Kind
		text              string
	}{
		{PendingPayment, AwaitingRestaurant, "", PaymentApproved, "Payment approved"},
		{AwaitingRestaurant, Preparing, "", Accepted, "accepted"},
		{Preparing, DriverAssigned, "", DriverOnTheWay, "heading to the restaurant"},
		{DriverAssigned, PickedUp, "", OutForDelivery, "out for delivery"},
		{PickedUp, Delivered, "", Completed, "delivered"},
		{Preparing, Refunding, "no_driver_available", RefundStarted, "no driver was available. A refund is on its way"},
		{Refunding, Cancelled, "customer_request", Ended, "refund of your cancelled order is complete"},
		{PendingPayment, Cancelled, "payment_declined", Ended, "cancelled because the payment was declined."},
		{PendingPayment, Cancelled, "", Ended, "Your order was cancelled."},
		{PendingPayment, Cancelled, "added_later", Ended, "Your order was cancelled."},
	}
	for _, c := range cases {
		notice, ok := ForStatus(c.previous, c.current, c.reason)
		if !ok || notice.Kind != c.kind || !strings.Contains(notice.Text, c.text) {
			t.Errorf("%s to %s (%q): got %+v, %v", c.previous, c.current, c.reason, notice, ok)
		}
	}
}

func TestEveryReasonIsExplained(t *testing.T) {
	for _, reason := range []Reason{"payment_declined", "payment_timeout", "customer_request",
		"restaurant_rejected", "restaurant_timeout", "no_driver_available"} {
		if notice, _ := ForStatus(Preparing, Refunding, reason); !strings.Contains(notice.Text, "because") {
			t.Errorf("%s: %q", reason, notice.Text)
		}
	}
}

func TestNothingToTellAboutANewOrder(t *testing.T) {
	if notice, ok := ForStatus("", PendingPayment, ""); ok {
		t.Fatalf("got %+v", notice)
	}
}

// The sender relies on the step to skip a notice that was overtaken.
func TestStepsFollowTheOrder(t *testing.T) {
	step := func(previous, current Status) int {
		notice, _ := ForStatus(previous, current, "")
		return notice.Step
	}
	flow := []int{
		step(PendingPayment, AwaitingRestaurant), step(AwaitingRestaurant, Preparing),
		step(Preparing, DriverAssigned), step(DriverAssigned, PickedUp), DriverNearby().Step,
		step(PickedUp, Delivered), step(Preparing, Refunding), step(Refunding, Cancelled),
	}
	for i := 1; i < len(flow); i++ {
		if flow[i] <= flow[i-1] {
			t.Fatalf("steps out of order: %v", flow)
		}
	}
}
