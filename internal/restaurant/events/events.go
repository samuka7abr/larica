// Package events is the border between the Restaurant service and Kafka.
package events

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	restaurantsv1 "github.com/samuka7abr/larica/gen/larica/events/restaurants/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
	"github.com/samuka7abr/larica/internal/restaurant"
)

// Topic is written only by the Restaurant service.
const Topic = "restaurants"

// OrdersTopic is where Order asks for approvals and tells the statuses.
const OrdersTopic = "orders"

// Service handles what Order tells.
type Service interface {
	Requested(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error
	Cancelled(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) error
}

// Route delivers to the service the approvals asked for, and the orders that no
// longer need an answer.
func Route(service Service) consumer.Route {
	return consumer.NewFilteredRoute(OrdersTopic, wanted, handler(service))
}

// wanted picks what handler acts on out of the topic. Most changes of status
// are not for the restaurant, and recording each of them made it fall behind.
func wanted(event *ordersv1.OrderEvent) bool {
	switch payload := event.GetPayload().(type) {
	case *ordersv1.OrderEvent_RestaurantApprovalRequested:
		return true
	case *ordersv1.OrderEvent_OrderStatusChanged:
		current := payload.OrderStatusChanged.GetCurrentStatus()
		return current == ordersv1.OrderStatus_ORDER_STATUS_REFUNDING || current == ordersv1.OrderStatus_ORDER_STATUS_CANCELLED
	}
	return false
}

func handler(service Service) consumer.Handler[*ordersv1.OrderEvent] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		switch payload := event.GetPayload().(type) {
		case *ordersv1.OrderEvent_RestaurantApprovalRequested:
			approval, err := decode(ctx, meta.OrderID, payload.RestaurantApprovalRequested)
			if err != nil {
				return err
			}
			return service.Requested(ctx, tx, approval)
		case *ordersv1.OrderEvent_OrderStatusChanged:
			switch payload.OrderStatusChanged.GetCurrentStatus() {
			case ordersv1.OrderStatus_ORDER_STATUS_REFUNDING, ordersv1.OrderStatus_ORDER_STATUS_CANCELLED:
				return service.Cancelled(ctx, tx, meta.OrderID)
			}
		}
		return nil // meant for another service
	}
}

func decode(ctx context.Context, orderID uuid.UUID, requested *ordersv1.RestaurantApprovalRequested) (restaurant.Approval, error) {
	if err := requested.GetExpiresAt().CheckValid(); err != nil {
		return restaurant.Approval{}, fmt.Errorf("%w: expires_at: %w", consumer.ErrInvalid, err)
	}
	if requested.GetRestaurantId() == "" || len(requested.GetItems()) == 0 {
		return restaurant.Approval{}, fmt.Errorf("%w: approval without restaurant_id or items", consumer.ErrInvalid)
	}
	items := make([]restaurant.ApprovalItem, len(requested.GetItems()))
	for i, item := range requested.GetItems() {
		items[i] = restaurant.ApprovalItem{
			MenuItemID:     item.GetMenuItemId(),
			Name:           item.GetName(),
			Quantity:       item.GetQuantity(),
			UnitPriceCents: item.GetUnitPrice().GetAmountCents(),
		}
	}
	// The trace that the answer continues is this one, of the consumer.
	carried := &commonv1.EventMetadata{}
	telemetry.Inject(ctx, carried)
	return restaurant.Approval{
		OrderID:      orderID,
		RestaurantID: requested.GetRestaurantId(),
		Items:        items,
		ExpiresAt:    requested.GetExpiresAt().AsTime(),
		State:        restaurant.Pending,
		Traceparent:  carried.GetTraceparent(),
	}, nil
}

var reasons = map[restaurant.Reason]restaurantsv1.RejectionReason{
	restaurant.Closed:          restaurantsv1.RejectionReason_REJECTION_REASON_CLOSED,
	restaurant.ItemUnavailable: restaurantsv1.RejectionReason_REJECTION_REASON_ITEM_UNAVAILABLE,
	restaurant.TooBusy:         restaurantsv1.RejectionReason_REJECTION_REASON_TOO_BUSY,
}

// Encode returns the message that carries the answer of an approval, in the
// trace of the order, whatever the one of ctx.
func Encode(ctx context.Context, eventID uuid.UUID, a restaurant.Approval) (outbox.Message, error) {
	envelope := &restaurantsv1.RestaurantEvent{Metadata: &commonv1.EventMetadata{
		EventId:    eventID.String(),
		Version:    1,
		OccurredAt: timestamppb.New(a.UpdatedAt),
		OrderId:    a.OrderID.String(),
	}}
	order := &commonv1.EventMetadata{Traceparent: a.Traceparent}
	telemetry.Inject(telemetry.Extract(ctx, order), envelope.Metadata)

	switch a.State {
	case restaurant.Accepted:
		envelope.Metadata.Type = "restaurant.accepted"
		envelope.Payload = &restaurantsv1.RestaurantEvent_RestaurantAccepted{
			RestaurantAccepted: &restaurantsv1.RestaurantAccepted{RestaurantId: a.RestaurantID},
		}
	case restaurant.Rejected:
		envelope.Metadata.Type = "restaurant.rejected"
		envelope.Payload = &restaurantsv1.RestaurantEvent_RestaurantRejected{
			RestaurantRejected: &restaurantsv1.RestaurantRejected{RestaurantId: a.RestaurantID, Reason: reasons[a.Reason]},
		}
	default:
		return outbox.Message{}, fmt.Errorf("no event for a %s approval", a.State)
	}

	value, err := proto.Marshal(envelope)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("encode %s: %w", envelope.Metadata.Type, err)
	}
	return outbox.Message{EventID: eventID, Topic: Topic, Key: a.OrderID.String(), Payload: value}, nil
}
