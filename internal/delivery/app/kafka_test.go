package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/delivery/adapters/events"
	"github.com/samuka7abr/larica/internal/delivery/adapters/pg"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const patience = 60 * time.Second

func (f *fixture) consume(broker *testenv.Kafka) {
	f.t.Helper()
	broker.CreateTopics(f.t, "orders", consumer.DeadLetterTopic("orders", "delivery"))
	c, err := consumer.New(broker.Broker, "delivery-"+uuid.NewString(), f.pool, events.Route(f.service, pg.In))
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.Close()
		_ = c.Run(ctx)
	}()
	f.t.Cleanup(func() { cancel(); <-done })
}

func message(orderID uuid.UUID, eventType string) *ordersv1.OrderEvent {
	return &ordersv1.OrderEvent{Metadata: &commonv1.EventMetadata{
		EventId: uuid.NewString(), OrderId: orderID.String(), Type: eventType, Version: 1,
		OccurredAt: timestamppb.Now(), Traceparent: parent,
	}}
}

func requested(orderID uuid.UUID) *ordersv1.OrderEvent {
	event := message(orderID, "delivery.requested")
	event.Payload = &ordersv1.OrderEvent_DeliveryRequested{DeliveryRequested: &ordersv1.DeliveryRequested{
		Pickup: &commonv1.GeoPoint{}, Dropoff: &commonv1.GeoPoint{},
	}}
	return event
}

func changed(orderID uuid.UUID, status ordersv1.OrderStatus) *ordersv1.OrderEvent {
	event := message(orderID, "order.status_changed")
	event.Payload = &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: &ordersv1.OrderStatusChanged{CurrentStatus: status}}
	return event
}

// send publishes the events and waits until all of them are processed.
func (f *fixture) send(broker *testenv.Kafka, all ...*ordersv1.OrderEvent) {
	f.t.Helper()
	producer := broker.Client(f.t)
	ids := map[string]bool{}
	for _, event := range all {
		value, err := proto.Marshal(event)
		if err != nil {
			f.t.Fatal(err)
		}
		record := &kgo.Record{Topic: "orders", Key: []byte(event.GetMetadata().GetOrderId()), Value: value}
		if err := producer.ProduceSync(f.t.Context(), record).FirstErr(); err != nil {
			f.t.Fatal(err)
		}
		ids[event.GetMetadata().GetEventId()] = true
	}
	testenv.Eventually(f.t, patience, func() error {
		for id := range ids {
			var done bool
			err := f.pool.QueryRow(f.t.Context(), "SELECT EXISTS (SELECT FROM processed_events WHERE event_id = $1)", id).Scan(&done)
			if err != nil || !done {
				return fmt.Errorf("event %s processed = %v, %w", id, done, err)
			}
		}
		return nil
	})
}

func TestRepeatedRequestCreatesOneDelivery(t *testing.T) {
	t.Parallel()
	broker := testenv.SharedKafka(t)
	f := newFixture(t)
	f.consume(broker)
	orderID := uuid.New()
	request := requested(orderID)
	f.send(broker, request)
	first := f.byOrder(orderID)
	f.assign(first, "ana")

	// Delivered again, then requested again as another event.
	f.send(broker, request, requested(orderID))
	if d := f.byOrder(orderID); d.ID != first.ID || d.Status != domain.StatusAssigned {
		t.Fatalf("got %+v, want the first delivery, %s", d, first.ID)
	}
	f.assertTypes(orderID, "delivery.assigned")
}

func TestOrderBeingRefundedOrCancelledNeedsNoDelivery(t *testing.T) {
	t.Parallel()
	broker := testenv.SharedKafka(t)
	f := newFixture(t)
	f.consume(broker)
	for _, status := range []ordersv1.OrderStatus{ordersv1.OrderStatus_ORDER_STATUS_REFUNDING, ordersv1.OrderStatus_ORDER_STATUS_CANCELLED} {
		waiting, assigned := uuid.New(), uuid.New()
		f.send(broker, requested(waiting), requested(assigned))
		f.assign(f.byOrder(assigned), "ana") // free again in the second round

		// The last order was cancelled before asking for a delivery.
		f.send(broker, changed(waiting, status), changed(assigned, status), changed(uuid.New(), status))
		f.assertStatus(waiting, domain.StatusCancelled)
		f.assertStatus(assigned, domain.StatusCancelled)
	}
}

func TestRequestRepeatedAfterTheCancellation(t *testing.T) {
	t.Parallel()
	broker := testenv.SharedKafka(t)
	f := newFixture(t)
	f.consume(broker)
	orderID := uuid.New()
	request := requested(orderID)
	f.send(broker, request, changed(orderID, ordersv1.OrderStatus_ORDER_STATUS_REFUNDING))
	f.send(broker, request, requested(orderID))
	f.assertStatus(orderID, domain.StatusCancelled)
}
