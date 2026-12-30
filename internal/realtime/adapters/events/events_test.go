package events

import (
	"errors"
	"testing"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/realtime/domain"
)

func TestStatusChange(t *testing.T) {
	const newer = 99 // a value added to the contract after this version
	for name, tt := range map[string]struct {
		event *ordersv1.OrderStatusChanged
		want  domain.StatusChange // empty if invalid
	}{
		"new order": {
			&ordersv1.OrderStatusChanged{CustomerId: "alice", CurrentStatus: ordersv1.OrderStatus_ORDER_STATUS_PENDING_PAYMENT},
			domain.StatusChange{CustomerID: "alice", Current: "pending_payment"},
		},
		"refund": {
			&ordersv1.OrderStatusChanged{
				CustomerId: "alice", PreviousStatus: ordersv1.OrderStatus_ORDER_STATUS_PREPARING, CurrentStatus: ordersv1.OrderStatus_ORDER_STATUS_REFUNDING,
				CancellationReason: ordersv1.CancellationReason_CANCELLATION_REASON_NO_DRIVER_AVAILABLE,
			},
			domain.StatusChange{CustomerID: "alice", Previous: "preparing", Current: "refunding", CancelReason: "no_driver_available"},
		},
		"newer reason": {
			&ordersv1.OrderStatusChanged{CustomerId: "alice", CurrentStatus: ordersv1.OrderStatus_ORDER_STATUS_CANCELLED, CancellationReason: newer},
			domain.StatusChange{CustomerID: "alice", Current: domain.StatusCancelled},
		},
		"newer status": {&ordersv1.OrderStatusChanged{CustomerId: "alice", CurrentStatus: newer}, domain.StatusChange{}},
		"no customer":  {&ordersv1.OrderStatusChanged{CurrentStatus: ordersv1.OrderStatus_ORDER_STATUS_PICKED_UP}, domain.StatusChange{}},
	} {
		got, err := statusChange(tt.event)
		if invalid := tt.want == (domain.StatusChange{}); invalid != errors.Is(err, consumer.ErrInvalid) || !invalid && got != tt.want {
			t.Errorf("%s: got %+v, %v, want %+v", name, got, err, tt.want)
		}
	}
}

func TestEventWithoutATimeIsInvalid(t *testing.T) {
	if _, err := occurredAt(&ordersv1.OrderEvent{Metadata: &commonv1.EventMetadata{}}); !errors.Is(err, consumer.ErrInvalid) {
		t.Errorf("got %v", err)
	}
}
