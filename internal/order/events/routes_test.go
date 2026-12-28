package events

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	restaurantsv1 "github.com/samuka7abr/larica/gen/larica/events/restaurants/v1"
	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

func check[E any](t *testing.T, convert func(E) (order.Reply, error), event E, want order.Reply) {
	t.Helper()
	got, err := convert(event)
	if want == nil {
		if !errors.Is(err, consumer.ErrInvalid) {
			t.Errorf("%T: got %v, want ErrInvalid", event, err)
		}
		return
	}
	if err != nil || got != want {
		t.Errorf("got %#v, %v, want %#v", got, err, want)
	}
}

func TestReplies(t *testing.T) {
	approved := &paymentsv1.PaymentApproved{PaymentId: "p"}
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentApproved{PaymentApproved: approved}}, order.PaymentApproved{PaymentID: "p"})
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentApproved{}}, nil)
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentDeclined{}}, order.PaymentDeclined{})
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentRefunded{}}, order.PaymentRefunded{})
	check(t, paymentReply, &paymentsv1.PaymentEvent{}, nil)

	check(t, restaurantReply, &restaurantsv1.RestaurantEvent{Payload: &restaurantsv1.RestaurantEvent_RestaurantAccepted{}}, order.RestaurantAccepted{})
	check(t, restaurantReply, &restaurantsv1.RestaurantEvent{Payload: &restaurantsv1.RestaurantEvent_RestaurantRejected{}}, order.RestaurantRejected{})
	check(t, restaurantReply, &restaurantsv1.RestaurantEvent{}, nil)

	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryAssigned{}}, order.DriverAssigned{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryFailed{}}, order.NoDriverAvailable{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryPickedUp{}}, order.OrderPickedUp{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryCompleted{}}, order.OrderDelivered{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{}, nil)
}

func TestDriverNearbyDoesNotReachTheOrder(t *testing.T) {
	handle := handler(func(_ context.Context, _ pgx.Tx, _ uuid.UUID, reply order.Reply) error {
		t.Errorf("applied %#v", reply)
		return nil
	}, deliveryReply)
	nearby := &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
		DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{DeliveryId: "d"},
	}}
	if err := handle(t.Context(), nil, consumer.Metadata{}, nearby); err != nil {
		t.Errorf("got %v, want it ignored", err)
	}
}
