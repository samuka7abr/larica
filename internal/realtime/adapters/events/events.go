// Package events converts the Kafka contract to what the gateway knows of an
// order.
package events

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/realtime/app"
	"github.com/samuka7abr/larica/internal/realtime/domain"
)

// Topics that the gateway reads.
const (
	OrdersTopic     = "orders"
	DeliveriesTopic = "deliveries"
)

// Views keeps the orders up to date. The other events are not for the customer.
func Views(orders *app.Orders) []consumer.View {
	return []consumer.View{
		consumer.NewView(OrdersTopic, func(_ context.Context, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
			at, err := occurredAt(event)
			if err != nil {
				return err
			}
			switch payload := event.GetPayload().(type) {
			case *ordersv1.OrderEvent_OrderStatusChanged:
				change, err := statusChange(payload.OrderStatusChanged)
				if err != nil {
					return err
				}
				orders.ChangeStatus(meta.OrderID, at, change)
			case *ordersv1.OrderEvent_DeliveryRequested:
				orders.SetRoute(meta.OrderID, at, domain.Route{
					Pickup:  point(payload.DeliveryRequested.GetPickup()),
					Dropoff: point(payload.DeliveryRequested.GetDropoff()),
				})
			}
			return nil
		}),
		consumer.NewView(DeliveriesTopic, func(_ context.Context, meta consumer.Metadata, event *deliveriesv1.DeliveryEvent) error {
			if event.GetDeliveryDriverNearby() == nil {
				return nil // the Order service turns the others into a status
			}
			at, err := occurredAt(event)
			if err != nil {
				return err
			}
			orders.DriverNearby(meta.OrderID, at)
			return nil
		}),
	}
}

func occurredAt(event consumer.Envelope) (time.Time, error) {
	at := event.GetMetadata().GetOccurredAt()
	if err := at.CheckValid(); err != nil {
		return time.Time{}, fmt.Errorf("%w: occurred_at: %w", consumer.ErrInvalid, err)
	}
	return at.AsTime(), nil
}

func statusChange(event *ordersv1.OrderStatusChanged) (domain.StatusChange, error) {
	change := domain.StatusChange{
		CustomerID:   event.GetCustomerId(),
		Previous:     domain.Status(name("ORDER_STATUS_", event.GetPreviousStatus())),
		Current:      domain.Status(name("ORDER_STATUS_", event.GetCurrentStatus())),
		CancelReason: name("CANCELLATION_REASON_", event.GetCancellationReason()),
	}
	if change.CustomerID == "" || change.Current == "" {
		return change, fmt.Errorf("%w: status changed without customer_id or to an unknown status", consumer.ErrInvalid)
	}
	return change, nil
}

// name turns ORDER_STATUS_PICKED_UP into "picked_up", as in the API of the
// Order service. It is empty for a value unspecified or not in the contract.
func name(prefix string, value protoreflect.Enum) string {
	known := value.Descriptor().Values().ByNumber(value.Number())
	if known == nil || value.Number() == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(string(known.Name()), prefix))
}

func point(p *commonv1.GeoPoint) domain.Point {
	return domain.Point{Latitude: p.GetLatitude(), Longitude: p.GetLongitude()}
}
