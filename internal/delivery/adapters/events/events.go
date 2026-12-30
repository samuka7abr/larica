// Package events is the border between the Delivery service and Kafka.
package events

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Topic is written only by the Delivery service.
const Topic = "deliveries"

const ordersTopic = "orders"

// Service handles what Order tells.
type Service interface {
	Request(ctx context.Context, tx app.Tx, request domain.Request) error
	Cancel(ctx context.Context, tx app.Tx, orderID uuid.UUID) error
}

// Route delivers to the service the commands of the orders topic, and the
// orders that no longer need a delivery.
// The in argument binds the storage to the transaction of each event.
func Route(service Service, in func(pgx.Tx) app.Tx) consumer.Route {
	return consumer.NewFilteredRoute(ordersTopic, wanted, handler(service, in))
}

// wanted picks what handler acts on out of the topic.
func wanted(event *ordersv1.OrderEvent) bool {
	switch payload := event.GetPayload().(type) {
	case *ordersv1.OrderEvent_DeliveryRequested:
		return true
	case *ordersv1.OrderEvent_OrderStatusChanged:
		current := payload.OrderStatusChanged.GetCurrentStatus()
		return current == ordersv1.OrderStatus_ORDER_STATUS_REFUNDING || current == ordersv1.OrderStatus_ORDER_STATUS_CANCELLED
	}
	return false
}

func handler(service Service, in func(pgx.Tx) app.Tx) consumer.Handler[*ordersv1.OrderEvent] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		switch payload := event.GetPayload().(type) {
		case *ordersv1.OrderEvent_DeliveryRequested:
			request, err := decode(meta.OrderID, event.GetMetadata(), payload.DeliveryRequested)
			if err != nil {
				return err
			}
			return service.Request(ctx, in(tx), request)
		case *ordersv1.OrderEvent_OrderStatusChanged:
			switch payload.OrderStatusChanged.GetCurrentStatus() {
			case ordersv1.OrderStatus_ORDER_STATUS_REFUNDING, ordersv1.OrderStatus_ORDER_STATUS_CANCELLED:
				return service.Cancel(ctx, in(tx), meta.OrderID)
			}
		}
		return nil // meant for another service
	}
}

func decode(orderID uuid.UUID, meta *commonv1.EventMetadata, requested *ordersv1.DeliveryRequested) (domain.Request, error) {
	if !meta.GetOccurredAt().IsValid() {
		return domain.Request{}, fmt.Errorf("%w: no occurred_at", consumer.ErrInvalid)
	}
	pickup, dropoff := location(requested.GetPickup()), location(requested.GetDropoff())
	// A missing point would become a real place in the ocean.
	if requested.GetPickup() == nil || requested.GetDropoff() == nil || !pickup.Valid() || !dropoff.Valid() {
		return domain.Request{}, fmt.Errorf("%w: delivery needs a valid pickup and dropoff", consumer.ErrInvalid)
	}
	return domain.Request{
		OrderID:     orderID,
		Pickup:      pickup,
		Dropoff:     domain.Address{Text: requested.GetDropoffAddress(), Location: dropoff},
		RequestedAt: meta.GetOccurredAt().AsTime(),
		Trace:       domain.Trace{Parent: meta.GetTraceparent(), State: meta.GetTracestate()},
	}, nil
}

func location(point *commonv1.GeoPoint) domain.Location {
	return domain.Location{Latitude: point.GetLatitude(), Longitude: point.GetLongitude()}
}

// Encode returns the message that carries the event of a delivery. The event
// goes in the trace of the order, whatever the one of ctx.
func Encode(ctx context.Context, eventID uuid.UUID, d domain.Delivery, event domain.Event) (outbox.Message, error) {
	envelope := &deliveriesv1.DeliveryEvent{Metadata: &commonv1.EventMetadata{
		EventId:    eventID.String(),
		Version:    1,
		OccurredAt: timestamppb.New(d.UpdatedAt),
		OrderId:    d.OrderID.String(),
	}}
	order := &commonv1.EventMetadata{Traceparent: d.Trace.Parent, Tracestate: d.Trace.State}
	telemetry.Inject(telemetry.Extract(ctx, order), envelope.Metadata)

	id := d.ID.String()
	switch e := event.(type) {
	case domain.Assigned:
		envelope.Metadata.Type = "delivery.assigned"
		envelope.Payload = &deliveriesv1.DeliveryEvent_DeliveryAssigned{
			DeliveryAssigned: &deliveriesv1.DeliveryAssigned{DeliveryId: id, DriverId: e.DriverID},
		}
	case domain.NoDriverAvailable:
		envelope.Metadata.Type = "delivery.failed"
		envelope.Payload = &deliveriesv1.DeliveryEvent_DeliveryFailed{DeliveryFailed: &deliveriesv1.DeliveryFailed{
			Reason: deliveriesv1.DeliveryFailureReason_DELIVERY_FAILURE_REASON_NO_DRIVER_AVAILABLE,
		}}
	case domain.PickedUp:
		envelope.Metadata.Type = "delivery.picked_up"
		envelope.Payload = &deliveriesv1.DeliveryEvent_DeliveryPickedUp{
			DeliveryPickedUp: &deliveriesv1.DeliveryPickedUp{DeliveryId: id},
		}
	case domain.DriverNearby:
		envelope.Metadata.Type = "delivery.driver_nearby"
		envelope.Payload = &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
			DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{DeliveryId: id},
		}
	case domain.Completed:
		envelope.Metadata.Type = "delivery.completed"
		envelope.Payload = &deliveriesv1.DeliveryEvent_DeliveryCompleted{
			DeliveryCompleted: &deliveriesv1.DeliveryCompleted{DeliveryId: id},
		}
	default:
		return outbox.Message{}, fmt.Errorf("no contract for event %T", event)
	}

	value, err := proto.Marshal(envelope)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("encode %s: %w", envelope.Metadata.Type, err)
	}
	return outbox.Message{EventID: eventID, Topic: Topic, Key: d.OrderID.String(), Payload: value}, nil
}
