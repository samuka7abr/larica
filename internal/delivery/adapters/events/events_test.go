package events

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
)

// noTx is for a handler whose service is a spy.
func noTx(pgx.Tx) app.Tx { return nil }

// spy remembers what it was asked.
type spy struct {
	requested []domain.Request
	cancelled []uuid.UUID
}

func (s *spy) Request(_ context.Context, _ app.Tx, request domain.Request) error {
	s.requested = append(s.requested, request)
	return nil
}

func (s *spy) Cancel(_ context.Context, _ app.Tx, orderID uuid.UUID) error {
	s.cancelled = append(s.cancelled, orderID)
	return nil
}

var at = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func requested() *ordersv1.OrderEvent {
	return &ordersv1.OrderEvent{
		Metadata: &commonv1.EventMetadata{OccurredAt: timestamppb.New(at), Traceparent: "parent", Tracestate: "state"},
		Payload: &ordersv1.OrderEvent_DeliveryRequested{DeliveryRequested: &ordersv1.DeliveryRequested{
			Pickup:         &commonv1.GeoPoint{Latitude: 1, Longitude: 2},
			Dropoff:        &commonv1.GeoPoint{Latitude: 3, Longitude: 4},
			DropoffAddress: "Rua Augusta, 100",
		}},
	}
}

func TestDeliveryRequested(t *testing.T) {
	service, orderID := &spy{}, uuid.New()
	if err := handler(service, noTx)(t.Context(), nil, consumer.Metadata{OrderID: orderID}, requested()); err != nil {
		t.Fatal(err)
	}
	want := domain.Request{
		OrderID:     orderID,
		Pickup:      domain.Location{Latitude: 1, Longitude: 2},
		Dropoff:     domain.Address{Text: "Rua Augusta, 100", Location: domain.Location{Latitude: 3, Longitude: 4}},
		RequestedAt: at,
		Trace:       domain.Trace{Parent: "parent", State: "state"},
	}
	if len(service.requested) != 1 || service.requested[0] != want {
		t.Fatalf("got %+v, want %+v", service.requested, want)
	}
}

func TestInvalidRequestsAreNotDeliveries(t *testing.T) {
	for name, spoil := range map[string]func(*ordersv1.OrderEvent){
		"no time":            func(e *ordersv1.OrderEvent) { e.Metadata.OccurredAt = nil },
		"no pickup":          func(e *ordersv1.OrderEvent) { e.GetDeliveryRequested().Pickup = nil },
		"no dropoff":         func(e *ordersv1.OrderEvent) { e.GetDeliveryRequested().Dropoff = nil },
		"dropoff off limits": func(e *ordersv1.OrderEvent) { e.GetDeliveryRequested().Dropoff.Latitude = 91 },
	} {
		service, event := &spy{}, requested()
		spoil(event)
		err := handler(service, noTx)(t.Context(), nil, consumer.Metadata{}, event)
		if !errors.Is(err, consumer.ErrInvalid) || len(service.requested) != 0 {
			t.Errorf("%s: got %v and %d requests", name, err, len(service.requested))
		}
	}
}

func TestOnlyRefundsAndCancellationsStopADelivery(t *testing.T) {
	for number, name := range ordersv1.OrderStatus_name {
		service := &spy{}
		status := &ordersv1.OrderStatusChanged{CurrentStatus: ordersv1.OrderStatus(number)}
		event := &ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: status}}
		if err := handler(service, noTx)(t.Context(), nil, consumer.Metadata{}, event); err != nil {
			t.Fatal(err)
		}
		want := name == "ORDER_STATUS_REFUNDING" || name == "ORDER_STATUS_CANCELLED"
		if got := wanted(event); got != want {
			t.Errorf("%s: wanted = %v", name, got)
		}
		if got := len(service.cancelled) == 1; got != want {
			t.Errorf("%s: cancelled = %v", name, got)
		}
	}
}

func TestEveryEventHasAContract(t *testing.T) {
	d := domain.Delivery{ID: uuid.New(), Request: domain.Request{OrderID: uuid.New()}, UpdatedAt: at}
	for _, event := range []domain.Event{
		domain.Assigned{DriverID: "ana"}, domain.NoDriverAvailable{}, domain.PickedUp{}, domain.DriverNearby{}, domain.Completed{},
	} {
		message, err := Encode(t.Context(), uuid.New(), d, event)
		if err != nil {
			t.Fatal(err)
		}
		var got deliveriesv1.DeliveryEvent
		if err := proto.Unmarshal(message.Payload, &got); err != nil {
			t.Fatal(err)
		}
		// The consumers send to the DLQ an event whose type is not its payload.
		payload := got.ProtoReflect().WhichOneof(got.ProtoReflect().Descriptor().Oneofs().ByName("payload"))
		if want := strings.Replace(string(payload.Name()), "_", ".", 1); got.GetMetadata().GetType() != want {
			t.Errorf("%T: type %q, want %q", event, got.GetMetadata().GetType(), want)
		}
		if message.Key != d.OrderID.String() || got.GetMetadata().GetOrderId() != message.Key || message.Topic != Topic {
			t.Errorf("%T: got %+v in %+v", event, got.GetMetadata(), message)
		}
	}
}

func TestOnlyTheCommandsToDeliveryAreWanted(t *testing.T) {
	other := &ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRequested{}}
	if !wanted(requested()) || wanted(other) {
		t.Error("want the request for a delivery, and no other command")
	}
}
