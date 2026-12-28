// Package restaurant is a stub: it answers every order by itself. The real
// service, with menus and people who accept orders, comes in M5.
package restaurant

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
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	restaurantsv1 "github.com/samuka7abr/larica/gen/larica/events/restaurants/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Topic is written only by the Restaurant service.
const Topic = "restaurants"

const ordersTopic = "orders"

// Route rejects a share of the orders, from 0 to 1, and accepts the others.
func Route(rejectRate float64, newID func() uuid.UUID, now func() time.Time) consumer.Route {
	return consumer.NewRoute(ordersTopic, func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		request := event.GetRestaurantApprovalRequested()
		if request == nil {
			return nil // meant for another service
		}

		id := newID()
		answer := &restaurantsv1.RestaurantEvent{Metadata: &commonv1.EventMetadata{
			EventId:    id.String(),
			Version:    1,
			OccurredAt: timestamppb.New(now()),
			OrderId:    meta.OrderID.String(),
		}}
		telemetry.Inject(ctx, answer.Metadata)
		if rand.Float64() < rejectRate { //nolint:gosec // a stub does not need to be unpredictable
			answer.Metadata.Type = "restaurant.rejected"
			answer.Payload = &restaurantsv1.RestaurantEvent_RestaurantRejected{RestaurantRejected: &restaurantsv1.RestaurantRejected{
				RestaurantId: request.GetRestaurantId(),
				Reason:       restaurantsv1.RejectionReason_REJECTION_REASON_TOO_BUSY,
			}}
		} else {
			answer.Metadata.Type = "restaurant.accepted"
			answer.Payload = &restaurantsv1.RestaurantEvent_RestaurantAccepted{RestaurantAccepted: &restaurantsv1.RestaurantAccepted{
				RestaurantId: request.GetRestaurantId(),
			}}
		}

		value, err := proto.Marshal(answer)
		if err != nil {
			return fmt.Errorf("encode %s: %w", answer.GetMetadata().GetType(), err)
		}
		slog.InfoContext(ctx, answer.GetMetadata().GetType(), "order_id", meta.OrderID, "event_id", id)
		return outbox.Write(ctx, tx, outbox.Message{EventID: id, Topic: Topic, Key: meta.OrderID.String(), Payload: value})
	})
}
