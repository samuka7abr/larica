package events_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/order/adapters/events"
	"github.com/samuka7abr/larica/internal/order/domain"
)

func TestEncode(t *testing.T) {
	eventID, orderID := uuid.New(), uuid.New()
	at := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

	tests := map[string]struct {
		event domain.Event
		want  *ordersv1.OrderEvent
	}{
		"order.status_changed": {
			domain.StatusChanged{CustomerID: "c", Previous: domain.StatusPreparing, Current: domain.StatusRefunding, Reason: domain.ReasonNoDriverAvailable},
			&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: &ordersv1.OrderStatusChanged{
				CustomerId:         "c",
				PreviousStatus:     ordersv1.OrderStatus_ORDER_STATUS_PREPARING,
				CurrentStatus:      ordersv1.OrderStatus_ORDER_STATUS_REFUNDING,
				CancellationReason: ordersv1.CancellationReason_CANCELLATION_REASON_NO_DRIVER_AVAILABLE,
			}}},
		},
		"payment.requested": {
			domain.PaymentRequested{CustomerID: "c", AmountCents: 100},
			&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRequested{PaymentRequested: &ordersv1.PaymentRequested{
				CustomerId: "c", Amount: &commonv1.Money{AmountCents: 100, CurrencyCode: "BRL"},
			}}},
		},
		"restaurant.approval_requested": {
			domain.ApprovalRequested{
				RestaurantID: "r", ExpiresAt: at,
				Items: []domain.Item{{MenuItemID: "m", Name: "Burger", Quantity: 2, UnitPriceCents: 50}},
			},
			&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_RestaurantApprovalRequested{RestaurantApprovalRequested: &ordersv1.RestaurantApprovalRequested{
				RestaurantId: "r", ExpiresAt: timestamppb.New(at),
				Items: []*ordersv1.OrderItem{{
					MenuItemId: "m", Name: "Burger", Quantity: 2,
					UnitPrice: &commonv1.Money{AmountCents: 50, CurrencyCode: "BRL"},
				}},
			}}},
		},
		"delivery.requested": {
			domain.DeliveryRequested{
				RestaurantID: "r",
				Pickup:       domain.Location{Latitude: 1, Longitude: 2},
				Dropoff:      domain.Address{Text: "Rua Augusta, 100", Location: domain.Location{Latitude: 3, Longitude: 4}},
			},
			&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_DeliveryRequested{DeliveryRequested: &ordersv1.DeliveryRequested{
				RestaurantId: "r", DropoffAddress: "Rua Augusta, 100",
				Pickup:  &commonv1.GeoPoint{Latitude: 1, Longitude: 2},
				Dropoff: &commonv1.GeoPoint{Latitude: 3, Longitude: 4},
			}}},
		},
		"payment.refund_requested": {
			domain.RefundRequested{PaymentID: "p", AmountCents: 100, Reason: domain.ReasonCustomerRequest},
			&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRefundRequested{PaymentRefundRequested: &ordersv1.PaymentRefundRequested{
				PaymentId: "p", Amount: &commonv1.Money{AmountCents: 100, CurrencyCode: "BRL"},
				Reason: ordersv1.CancellationReason_CANCELLATION_REASON_CUSTOMER_REQUEST,
			}}},
		},
	}
	for eventType, tt := range tests {
		t.Run(eventType, func(t *testing.T) {
			message, err := events.Encode(t.Context(), eventID, orderID, at, tt.event)
			if err != nil {
				t.Fatal(err)
			}
			if message.EventID != eventID || message.Topic != "orders" || message.Key != orderID.String() {
				t.Fatalf("got %+v", message)
			}
			got := &ordersv1.OrderEvent{}
			if err := proto.Unmarshal(message.Payload, got); err != nil {
				t.Fatal(err)
			}
			meta := got.GetMetadata()
			if meta.GetEventId() != eventID.String() || meta.GetOrderId() != orderID.String() ||
				meta.GetType() != eventType || meta.GetVersion() != 1 || !meta.GetOccurredAt().AsTime().Equal(at) {
				t.Fatalf("got metadata %v", meta)
			}
			got.Metadata = nil
			if !proto.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEveryStatusIsInTheContract(t *testing.T) {
	for _, status := range domain.Statuses() {
		message, err := events.Encode(t.Context(), uuid.New(), uuid.New(), time.Now(), domain.StatusChanged{Current: status})
		if err != nil {
			t.Fatal(err)
		}
		got := &ordersv1.OrderEvent{}
		if err := proto.Unmarshal(message.Payload, got); err != nil {
			t.Fatal(err)
		}
		want := "ORDER_STATUS_" + strings.ToUpper(string(status))
		if name := got.GetOrderStatusChanged().GetCurrentStatus().String(); name != want {
			t.Errorf("%s became %s", status, name)
		}
	}
}

func TestEveryReasonIsInTheContract(t *testing.T) {
	for _, reason := range []domain.CancelReason{
		domain.ReasonPaymentDeclined, domain.ReasonPaymentTimeout, domain.ReasonCustomerRequest,
		domain.ReasonRestaurantRejected, domain.ReasonRestaurantTimeout, domain.ReasonNoDriverAvailable,
	} {
		message, err := events.Encode(t.Context(), uuid.New(), uuid.New(), time.Now(), domain.RefundRequested{Reason: reason})
		if err != nil {
			t.Fatal(err)
		}
		got := &ordersv1.OrderEvent{}
		if err := proto.Unmarshal(message.Payload, got); err != nil {
			t.Fatal(err)
		}
		want := "CANCELLATION_REASON_" + strings.ToUpper(string(reason))
		if name := got.GetPaymentRefundRequested().GetReason().String(); name != want {
			t.Errorf("%s became %s", reason, name)
		}
	}
}
