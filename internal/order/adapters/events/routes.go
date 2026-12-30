package events

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	restaurantsv1 "github.com/samuka7abr/larica/gen/larica/events/restaurants/v1"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

// Topics with the replies to the commands of the saga.
const (
	paymentsTopic    = "payments"
	restaurantsTopic = "restaurants"
	deliveriesTopic  = "deliveries"
)

// Service applies the replies to the orders.
type Service interface {
	Apply(ctx context.Context, tx app.Tx, orderID uuid.UUID, reply domain.Reply) error
}

// Routes delivers the replies of the other services. The in argument binds the
// storage to the transaction of each reply.
func Routes(service Service, in func(pgx.Tx) app.Tx) []consumer.Route {
	return []consumer.Route{
		consumer.NewRoute(paymentsTopic, handler(service, in, paymentReply)),
		consumer.NewRoute(restaurantsTopic, handler(service, in, restaurantReply)),
		consumer.NewFilteredRoute(deliveriesTopic, movesTheOrder, handler(service, in, deliveryReply)),
	}
}

// movesTheOrder leaves out what is only for the other readers of a delivery.
func movesTheOrder(event *deliveriesv1.DeliveryEvent) bool {
	return event.GetDeliveryDriverNearby() == nil
}

func handler[E consumer.Envelope](service Service, in func(pgx.Tx) app.Tx, convert func(E) (domain.Reply, error)) consumer.Handler[E] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event E) error {
		reply, err := convert(event)
		if err != nil {
			return err
		}
		err = service.Apply(ctx, in(tx), meta.OrderID, reply)
		// The order is committed before it asks for anything, so a reply to one
		// that does not exist will never have it.
		if errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("%w: %w", consumer.ErrInvalid, err)
		}
		return err
	}
}

func paymentReply(event *paymentsv1.PaymentEvent) (domain.Reply, error) {
	switch payload := event.GetPayload().(type) {
	case *paymentsv1.PaymentEvent_PaymentApproved:
		id := payload.PaymentApproved.GetPaymentId()
		if id == "" {
			return nil, fmt.Errorf("%w: payment approved without payment_id", consumer.ErrInvalid)
		}
		return domain.PaymentApproved{PaymentID: id}, nil
	case *paymentsv1.PaymentEvent_PaymentDeclined:
		return domain.PaymentDeclined{}, nil
	case *paymentsv1.PaymentEvent_PaymentRefunded:
		return domain.PaymentRefunded{}, nil
	default:
		return nil, unexpected(payload)
	}
}

func restaurantReply(event *restaurantsv1.RestaurantEvent) (domain.Reply, error) {
	switch payload := event.GetPayload().(type) {
	case *restaurantsv1.RestaurantEvent_RestaurantAccepted:
		return domain.RestaurantAccepted{}, nil
	case *restaurantsv1.RestaurantEvent_RestaurantRejected:
		return domain.RestaurantRejected{}, nil
	default:
		return nil, unexpected(payload)
	}
}

func deliveryReply(event *deliveriesv1.DeliveryEvent) (domain.Reply, error) {
	switch payload := event.GetPayload().(type) {
	case *deliveriesv1.DeliveryEvent_DeliveryAssigned:
		return domain.DriverAssigned{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryFailed:
		return domain.NoDriverAvailable{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryPickedUp:
		return domain.OrderPickedUp{}, nil
	case *deliveriesv1.DeliveryEvent_DeliveryCompleted:
		return domain.OrderDelivered{}, nil
	default:
		return nil, unexpected(payload)
	}
}

// unexpected fails until someone decides what a new payload means here.
func unexpected(payload any) error {
	return fmt.Errorf("%w: no reply for payload %T", consumer.ErrInvalid, payload)
}
