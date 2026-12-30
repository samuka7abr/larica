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
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

// Topic is written only by the Restaurant service.
const Topic = "restaurants"

// OrdersTopic is where Order asks for approvals and tells the statuses.
const OrdersTopic = "orders"

// Service handles what Order tells.
type Service interface {
	Requested(ctx context.Context, tx app.Tx, approval domain.Approval) error
	Cancelled(ctx context.Context, tx app.Tx, orderID uuid.UUID) error
}

// Route delivers to the service the approvals asked for, and the orders that no
// longer need an answer.
// The in argument binds the storage to the transaction of each event.
func Route(service Service, in func(pgx.Tx) app.Tx) consumer.Route {
	return consumer.NewFilteredRoute(OrdersTopic, wanted, handler(service, in))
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

func handler(service Service, in func(pgx.Tx) app.Tx) consumer.Handler[*ordersv1.OrderEvent] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		if requested := event.GetRestaurantApprovalRequested(); requested != nil {
			approval, err := decode(ctx, meta.OrderID, requested)
			if err != nil {
				return err
			}
			return service.Requested(ctx, in(tx), approval)
		}
		if wanted(event) {
			return service.Cancelled(ctx, in(tx), meta.OrderID)
		}
		return nil // meant for another service
	}
}

func decode(ctx context.Context, orderID uuid.UUID, requested *ordersv1.RestaurantApprovalRequested) (domain.Approval, error) {
	if err := requested.GetExpiresAt().CheckValid(); err != nil {
		return domain.Approval{}, fmt.Errorf("%w: expires_at: %w", consumer.ErrInvalid, err)
	}
	if requested.GetRestaurantId() == "" || len(requested.GetItems()) == 0 {
		return domain.Approval{}, fmt.Errorf("%w: approval without restaurant_id or items", consumer.ErrInvalid)
	}
	items := make([]domain.ApprovalItem, len(requested.GetItems()))
	for i, item := range requested.GetItems() {
		items[i] = domain.ApprovalItem{
			MenuItemID:     item.GetMenuItemId(),
			Name:           item.GetName(),
			Quantity:       item.GetQuantity(),
			UnitPriceCents: item.GetUnitPrice().GetAmountCents(),
		}
	}
	// The trace that the answer continues is this one, of the consumer.
	carried := &commonv1.EventMetadata{}
	telemetry.Inject(ctx, carried)
	return domain.Approval{
		OrderID:      orderID,
		RestaurantID: requested.GetRestaurantId(),
		Items:        items,
		ExpiresAt:    requested.GetExpiresAt().AsTime(),
		State:        domain.Pending,
		Traceparent:  carried.GetTraceparent(),
	}, nil
}

var reasons = map[domain.Reason]restaurantsv1.RejectionReason{
	domain.Closed:          restaurantsv1.RejectionReason_REJECTION_REASON_CLOSED,
	domain.ItemUnavailable: restaurantsv1.RejectionReason_REJECTION_REASON_ITEM_UNAVAILABLE,
	domain.TooBusy:         restaurantsv1.RejectionReason_REJECTION_REASON_TOO_BUSY,
}

// Encode returns the message that carries the answer of an approval, in the
// trace of the order, whatever the one of ctx.
func Encode(ctx context.Context, eventID uuid.UUID, a domain.Approval) (outbox.Message, error) {
	envelope := &restaurantsv1.RestaurantEvent{Metadata: &commonv1.EventMetadata{
		EventId:    eventID.String(),
		Version:    1,
		OccurredAt: timestamppb.New(a.UpdatedAt),
		OrderId:    a.OrderID.String(),
	}}
	order := &commonv1.EventMetadata{Traceparent: a.Traceparent}
	telemetry.Inject(telemetry.Extract(ctx, order), envelope.Metadata)

	switch a.State {
	case domain.Accepted:
		envelope.Metadata.Type = "restaurant.accepted"
		envelope.Payload = &restaurantsv1.RestaurantEvent_RestaurantAccepted{
			RestaurantAccepted: &restaurantsv1.RestaurantAccepted{RestaurantId: a.RestaurantID},
		}
	case domain.Rejected:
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
