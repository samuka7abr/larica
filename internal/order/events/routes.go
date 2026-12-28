package events

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	restaurantsv1 "github.com/samuka7abr/larica/gen/larica/events/restaurants/v1"
	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

// Topics with the replies to the commands of the saga.
const (
	paymentsTopic    = "payments"
	restaurantsTopic = "restaurants"
	deliveriesTopic  = "deliveries"
)

// Apply gives a reply to an order.
type Apply func(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, reply order.Reply) error

// Routes delivers the replies of the other services.
func Routes(apply Apply) []consumer.Route {
	return []consumer.Route{
		route(paymentsTopic, apply, paymentReply),
		route(restaurantsTopic, apply, restaurantReply),
		route(deliveriesTopic, apply, deliveryReply),
	}
}

func route[E consumer.Envelope](topic string, apply Apply, convert func(E) (order.Reply, error)) consumer.Route {
	return consumer.NewRoute(topic, handler(apply, convert))
}

// handler skips the events that convert to no reply.
func handler[E consumer.Envelope](apply Apply, convert func(E) (order.Reply, error)) consumer.Handler[E] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event E) error {
		reply, err := convert(event)
		if err != nil || reply == nil {
			return err
		}
		return apply(ctx, tx, meta.OrderID, reply)
	}
}

func paymentReply(event *paymentsv1.PaymentEvent) (order.Reply, error) {
	switch payload := event.GetPayload().(type) {
	case *paymentsv1.PaymentEvent_PaymentApproved:
		id := payload.PaymentApproved.GetPaymentId()
		if id == "" {
			return nil, fmt.Errorf("%w: payment approved without payment_id", consumer.ErrInvalid)
		}
		return order.PaymentApproved{PaymentID: id}, nil
	case *paymentsv1.PaymentEvent_PaymentDeclined:
		return order.PaymentDeclined{}, nil
	case *paymentsv1.PaymentEvent_PaymentRefunded:
		return order.PaymentRefunded{}, nil
	default:
		return nil, unexpected(payload)
	}
}

func restaurantReply(event *restaurantsv1.RestaurantEvent) (order.Reply, error) {
	switch payload := event.GetPayload().(type) {
	case *restaurantsv1.RestaurantEvent_RestaurantAccepted:
		return order.RestaurantAccepted{}, nil
	case *restaurantsv1.RestaurantEvent_RestaurantRejected:
		return order.RestaurantRejected{}, nil
	default:
		return nil, unexpected(payload)
	}
}

func deliveryReply(event *deliveriesv1.DeliveryEvent) (order.Reply, error) {
	switch payload := event.GetPayload().(type) {
	case *deliveriesv1.DeliveryEvent_DeliveryAssigned:
		return order.DriverAssigned{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryFailed:
		return order.NoDriverAvailable{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryPickedUp:
		return order.OrderPickedUp{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryCompleted:
		return order.OrderDelivered{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryDriverNearby:
		return nil, nil // only for the real-time gateway
	default:
		return nil, unexpected(payload)
	}
}

// unexpected fails until someone decides what a new payload means here.
func unexpected(payload any) error {
	return fmt.Errorf("%w: no reply for payload %T", consumer.ErrInvalid, payload)
}
