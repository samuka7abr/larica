// Package events converts the events of the Order domain to the Kafka contract.
package events

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/platform/outbox"
)

// Topic is written only by the Order service.
const Topic = "orders"

const currency = "BRL"

// Encode returns the message that carries the event of an order.
func Encode(eventID, orderID uuid.UUID, at time.Time, event order.Event) (outbox.Message, error) {
	envelope := &ordersv1.OrderEvent{Metadata: &commonv1.EventMetadata{
		EventId:    eventID.String(),
		Version:    1,
		OccurredAt: timestamppb.New(at),
		OrderId:    orderID.String(),
	}}

	switch e := event.(type) {
	case order.StatusChanged:
		envelope.Metadata.Type = "order.status_changed"
		envelope.Payload = &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: &ordersv1.OrderStatusChanged{
			CustomerId:         e.CustomerID,
			PreviousStatus:     status(e.Previous),
			CurrentStatus:      status(e.Current),
			CancellationReason: reason(e.Reason),
		}}
	case order.PaymentRequested:
		envelope.Metadata.Type = "payment.requested"
		envelope.Payload = &ordersv1.OrderEvent_PaymentRequested{PaymentRequested: &ordersv1.PaymentRequested{
			CustomerId: e.CustomerID,
			Amount:     money(e.AmountCents),
		}}
	case order.RefundRequested:
		envelope.Metadata.Type = "payment.refund_requested"
		envelope.Payload = &ordersv1.OrderEvent_PaymentRefundRequested{PaymentRefundRequested: &ordersv1.PaymentRefundRequested{
			PaymentId: e.PaymentID,
			Amount:    money(e.AmountCents),
			Reason:    reason(e.Reason),
		}}
	default:
		return outbox.Message{}, fmt.Errorf("no contract for event %T", event)
	}

	payload, err := proto.Marshal(envelope)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("encode %s: %w", envelope.Metadata.Type, err)
	}
	return outbox.Message{EventID: eventID, Topic: Topic, Key: orderID.String(), Payload: payload}, nil
}

func money(cents int64) *commonv1.Money {
	return &commonv1.Money{AmountCents: cents, CurrencyCode: currency}
}

func status(s order.Status) ordersv1.OrderStatus {
	switch s {
	case order.StatusPendingPayment:
		return ordersv1.OrderStatus_ORDER_STATUS_PENDING_PAYMENT
	case order.StatusAwaitingRestaurant:
		return ordersv1.OrderStatus_ORDER_STATUS_AWAITING_RESTAURANT
	case order.StatusPreparing:
		return ordersv1.OrderStatus_ORDER_STATUS_PREPARING
	case order.StatusDriverAssigned:
		return ordersv1.OrderStatus_ORDER_STATUS_DRIVER_ASSIGNED
	case order.StatusPickedUp:
		return ordersv1.OrderStatus_ORDER_STATUS_PICKED_UP
	case order.StatusDelivered:
		return ordersv1.OrderStatus_ORDER_STATUS_DELIVERED
	case order.StatusRefunding:
		return ordersv1.OrderStatus_ORDER_STATUS_REFUNDING
	case order.StatusCancelled:
		return ordersv1.OrderStatus_ORDER_STATUS_CANCELLED
	default:
		return ordersv1.OrderStatus_ORDER_STATUS_UNSPECIFIED
	}
}

func reason(r order.CancelReason) ordersv1.CancellationReason {
	switch r {
	case order.ReasonPaymentDeclined:
		return ordersv1.CancellationReason_CANCELLATION_REASON_PAYMENT_DECLINED
	case order.ReasonPaymentTimeout:
		return ordersv1.CancellationReason_CANCELLATION_REASON_PAYMENT_TIMEOUT
	case order.ReasonCustomerRequest:
		return ordersv1.CancellationReason_CANCELLATION_REASON_CUSTOMER_REQUEST
	case order.ReasonRestaurantRejected:
		return ordersv1.CancellationReason_CANCELLATION_REASON_RESTAURANT_REJECTED
	case order.ReasonRestaurantTimeout:
		return ordersv1.CancellationReason_CANCELLATION_REASON_RESTAURANT_TIMEOUT
	case order.ReasonNoDriverAvailable:
		return ordersv1.CancellationReason_CANCELLATION_REASON_NO_DRIVER_AVAILABLE
	default:
		return ordersv1.CancellationReason_CANCELLATION_REASON_UNSPECIFIED
	}
}
