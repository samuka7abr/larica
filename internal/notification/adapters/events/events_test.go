package events

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/notification/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

// noTx is for a handler whose service is a spy.
func noTx(pgx.Tx) app.Tx { return nil }

// spy remembers what it was asked.
type spy struct {
	changes []domain.StatusChange
	nearby  []domain.Event
}

func (s *spy) StatusChanged(_ context.Context, _ app.Tx, change domain.StatusChange) error {
	s.changes = append(s.changes, change)
	return nil
}

func (s *spy) DriverNearby(_ context.Context, _ app.Tx, event domain.Event) error {
	s.nearby = append(s.nearby, event)
	return nil
}

var (
	at   = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	meta = consumer.Metadata{EventID: uuid.New(), OrderID: uuid.New()}
	want = domain.Event{
		ID: meta.EventID, OrderID: meta.OrderID, OccurredAt: at,
		Trace: domain.Trace{Parent: "parent", State: "state"},
	}
)

func metadata() *commonv1.EventMetadata {
	return &commonv1.EventMetadata{OccurredAt: timestamppb.New(at), Traceparent: "parent", Tracestate: "state"}
}

func changed(customerID string, current ordersv1.OrderStatus) *ordersv1.OrderEvent {
	return &ordersv1.OrderEvent{Metadata: metadata(), Payload: &ordersv1.OrderEvent_OrderStatusChanged{
		OrderStatusChanged: &ordersv1.OrderStatusChanged{
			CustomerId:         customerID,
			PreviousStatus:     ordersv1.OrderStatus_ORDER_STATUS_PREPARING,
			CurrentStatus:      current,
			CancellationReason: ordersv1.CancellationReason_CANCELLATION_REASON_NO_DRIVER_AVAILABLE,
		},
	}}
}

func nearby() *deliveriesv1.DeliveryEvent {
	return &deliveriesv1.DeliveryEvent{Metadata: metadata(), Payload: &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
		DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{},
	}}
}

func TestStatusChanged(t *testing.T) {
	service := &spy{}
	event := changed("alice", ordersv1.OrderStatus_ORDER_STATUS_REFUNDING)
	if err := orderHandler(service, noTx)(t.Context(), nil, meta, event); err != nil {
		t.Fatal(err)
	}
	expected := domain.StatusChange{
		Event: want, CustomerID: "alice",
		Previous: domain.Preparing, Current: domain.Refunding, Reason: "no_driver_available",
	}
	if len(service.changes) != 1 || service.changes[0] != expected {
		t.Fatalf("got %+v", service.changes)
	}
}

func TestDriverNearby(t *testing.T) {
	service := &spy{}
	if err := deliveryHandler(service, noTx)(t.Context(), nil, meta, nearby()); err != nil {
		t.Fatal(err)
	}
	if len(service.nearby) != 1 || service.nearby[0] != want {
		t.Fatalf("got %+v", service.nearby)
	}
}

func TestOtherEventsAreIgnored(t *testing.T) {
	service := &spy{}
	command := &ordersv1.OrderEvent{Metadata: metadata(), Payload: &ordersv1.OrderEvent_PaymentRequested{}}
	assigned := &deliveriesv1.DeliveryEvent{Metadata: metadata(), Payload: &deliveriesv1.DeliveryEvent_DeliveryAssigned{}}
	err := errors.Join(
		orderHandler(service, noTx)(t.Context(), nil, meta, command),
		deliveryHandler(service, noTx)(t.Context(), nil, meta, assigned))
	if wantedOrder(command) || wantedDelivery(assigned) {
		t.Error("an event meant for another service is wanted")
	}
	if !wantedOrder(changed("alice", ordersv1.OrderStatus_ORDER_STATUS_DELIVERED)) || !wantedDelivery(nearby()) {
		t.Error("an event of the customer is not wanted")
	}
	if err != nil || len(service.changes)+len(service.nearby) != 0 {
		t.Fatalf("got %+v, %v", service, err)
	}
}

func TestInvalidEvents(t *testing.T) {
	noTime := changed("alice", ordersv1.OrderStatus_ORDER_STATUS_DELIVERED)
	noTime.Metadata.OccurredAt = nil
	nearbyNoTime := nearby()
	nearbyNoTime.Metadata.OccurredAt = nil
	service := &spy{}
	for name, err := range map[string]error{
		"no time":           orderHandler(service, noTx)(t.Context(), nil, meta, noTime),
		"no customer":       orderHandler(service, noTx)(t.Context(), nil, meta, changed("", ordersv1.OrderStatus_ORDER_STATUS_DELIVERED)),
		"no status":         orderHandler(service, noTx)(t.Context(), nil, meta, changed("alice", 0)),
		"unknown status":    orderHandler(service, noTx)(t.Context(), nil, meta, changed("alice", 99)),
		"nearby at no time": deliveryHandler(service, noTx)(t.Context(), nil, meta, nearbyNoTime),
	} {
		if !errors.Is(err, consumer.ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if len(service.changes)+len(service.nearby) != 0 {
		t.Fatalf("got %+v", service)
	}
}
