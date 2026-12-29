package events

import (
	"testing"

	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
)

func TestOnlyTheCommandsToPaymentAreWanted(t *testing.T) {
	for name, test := range map[string]struct {
		event *ordersv1.OrderEvent
		want  bool
	}{
		"charge":   {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRequested{}}, true},
		"refund":   {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRefundRequested{}}, true},
		"status":   {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_OrderStatusChanged{}}, false},
		"delivery": {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_DeliveryRequested{}}, false},
	} {
		if got := wanted(test.event); got != test.want {
			t.Errorf("%s: wanted = %v", name, got)
		}
	}
}
