package delivery

// This file is a stub: a driver appears, picks up and delivers at once. It is
// what cmd/delivery runs until task 10 of M3, and uses nothing of the rest.

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Topic is written only by the Delivery service.
const Topic = "deliveries"

const (
	ordersTopic = "orders"
	stubDriver  = "stub-driver"
)

// Route finds no driver for a share of the orders, from 0 to 1, and delivers
// the others.
func Route(failureRate float64, newID func() uuid.UUID, now func() time.Time) consumer.Route {
	return consumer.NewRoute(ordersTopic, func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		if event.GetDeliveryRequested() == nil {
			return nil // meant for another service
		}

		id := newID().String()
		answers := []*deliveriesv1.DeliveryEvent{
			{Metadata: &commonv1.EventMetadata{Type: "delivery.assigned", Version: 1}, Payload: &deliveriesv1.DeliveryEvent_DeliveryAssigned{
				DeliveryAssigned: &deliveriesv1.DeliveryAssigned{DeliveryId: id, DriverId: stubDriver},
			}},
			{Metadata: &commonv1.EventMetadata{Type: "delivery.picked_up", Version: 1}, Payload: &deliveriesv1.DeliveryEvent_DeliveryPickedUp{
				DeliveryPickedUp: &deliveriesv1.DeliveryPickedUp{DeliveryId: id},
			}},
			{Metadata: &commonv1.EventMetadata{Type: "delivery.completed", Version: 1}, Payload: &deliveriesv1.DeliveryEvent_DeliveryCompleted{
				DeliveryCompleted: &deliveriesv1.DeliveryCompleted{DeliveryId: id},
			}},
		}
		if rand.Float64() < failureRate { //nolint:gosec // a stub does not need to be unpredictable
			answers = []*deliveriesv1.DeliveryEvent{{Metadata: &commonv1.EventMetadata{Type: "delivery.failed", Version: 1}, Payload: &deliveriesv1.DeliveryEvent_DeliveryFailed{
				DeliveryFailed: &deliveriesv1.DeliveryFailed{
					Reason: deliveriesv1.DeliveryFailureReason_DELIVERY_FAILURE_REASON_NO_DRIVER_AVAILABLE,
				},
			}}}
		}

		for _, answer := range answers {
			eventID := newID()
			answer.Metadata.EventId = eventID.String()
			answer.Metadata.OrderId = meta.OrderID.String()
			answer.Metadata.OccurredAt = timestamppb.New(now())
			telemetry.Inject(ctx, answer.Metadata)
			value, err := proto.Marshal(answer)
			if err != nil {
				return fmt.Errorf("encode %s: %w", answer.GetMetadata().GetType(), err)
			}
			message := outbox.Message{EventID: eventID, Topic: Topic, Key: meta.OrderID.String(), Payload: value}
			if err := outbox.Write(ctx, tx, message); err != nil {
				return err
			}
			slog.InfoContext(ctx, answer.GetMetadata().GetType(), "order_id", meta.OrderID, "event_id", eventID)
		}
		return nil
	})
}
