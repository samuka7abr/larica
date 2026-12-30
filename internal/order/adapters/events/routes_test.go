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
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

func check[E any](t *testing.T, convert func(E) (domain.Reply, error), event E, want domain.Reply) {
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
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentApproved{PaymentApproved: approved}}, domain.PaymentApproved{PaymentID: "p"})
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentApproved{}}, nil)
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentDeclined{}}, domain.PaymentDeclined{})
	check(t, paymentReply, &paymentsv1.PaymentEvent{Payload: &paymentsv1.PaymentEvent_PaymentRefunded{}}, domain.PaymentRefunded{})
	check(t, paymentReply, &paymentsv1.PaymentEvent{}, nil)

	check(t, restaurantReply, &restaurantsv1.RestaurantEvent{Payload: &restaurantsv1.RestaurantEvent_RestaurantAccepted{}}, domain.RestaurantAccepted{})
	check(t, restaurantReply, &restaurantsv1.RestaurantEvent{Payload: &restaurantsv1.RestaurantEvent_RestaurantRejected{}}, domain.RestaurantRejected{})
	check(t, restaurantReply, &restaurantsv1.RestaurantEvent{}, nil)

	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryAssigned{}}, domain.DriverAssigned{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryFailed{}}, domain.NoDriverAvailable{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryPickedUp{}}, domain.OrderPickedUp{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryCompleted{}}, domain.OrderDelivered{})
	check(t, deliveryReply, &deliveriesv1.DeliveryEvent{}, nil)
}

func TestDriverNearbyDoesNotReachTheOrder(t *testing.T) {
	nearby := &deliveriesv1.DeliveryEvent{Payload: &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
		DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{DeliveryId: "d"},
	}}
	if movesTheOrder(nearby) {
		t.Error("the event is read")
	}
}

// failing is a Service that answers every reply with err.
type failing struct{ err error }

func (f failing) Apply(context.Context, app.Tx, uuid.UUID, domain.Reply) error { return f.err }

func TestReplyToAnUnknownOrderIsInvalid(t *testing.T) {
	handle := handler(failing{domain.ErrNotFound}, func(pgx.Tx) app.Tx { return nil }, restaurantReply)
	accepted := &restaurantsv1.RestaurantEvent{Payload: &restaurantsv1.RestaurantEvent_RestaurantAccepted{}}
	if err := handle(t.Context(), nil, consumer.Metadata{}, accepted); !errors.Is(err, consumer.ErrInvalid) {
		t.Errorf("got %v, want ErrInvalid", err)
	}
}
