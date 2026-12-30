// Package events is the border between the Notification service and Kafka.
package events

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/reflect/protoreflect"

	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/notification/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

// Topics that the service reads.
const (
	OrdersTopic     = "orders"
	DeliveriesTopic = "deliveries"
)

// Service records what the customer has to be told.
type Service interface {
	StatusChanged(ctx context.Context, tx app.Tx, change domain.StatusChange) error
	DriverNearby(ctx context.Context, tx app.Tx, event domain.Event) error
}

// Routes delivers to the service the events that concern the customer.
// The in argument binds the storage to the transaction of each event.
func Routes(service Service, in func(pgx.Tx) app.Tx) []consumer.Route {
	return []consumer.Route{
		consumer.NewFilteredRoute(OrdersTopic, wantedOrder, orderHandler(service, in)),
		consumer.NewFilteredRoute(DeliveriesTopic, wantedDelivery, deliveryHandler(service, in)),
	}
}

// The commands of the orders topic are meant for other services.
func wantedOrder(event *ordersv1.OrderEvent) bool { return event.GetOrderStatusChanged() != nil }

// The Order service turns the other events of a delivery into a status.
func wantedDelivery(event *deliveriesv1.DeliveryEvent) bool {
	return event.GetDeliveryDriverNearby() != nil
}

func orderHandler(service Service, in func(pgx.Tx) app.Tx) consumer.Handler[*ordersv1.OrderEvent] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		changed := event.GetOrderStatusChanged()
		if changed == nil {
			return nil // a command meant for another service
		}
		caused, err := decode(meta, event)
		if err != nil {
			return err
		}
		change := domain.StatusChange{
			Event:      caused,
			CustomerID: changed.GetCustomerId(),
			Previous:   domain.Status(name("ORDER_STATUS_", changed.GetPreviousStatus())),
			Current:    domain.Status(name("ORDER_STATUS_", changed.GetCurrentStatus())),
			Reason:     domain.Reason(name("CANCELLATION_REASON_", changed.GetCancellationReason())),
		}
		if change.CustomerID == "" || change.Current == "" {
			return fmt.Errorf("%w: status changed without customer_id or to an unknown status", consumer.ErrInvalid)
		}
		return service.StatusChanged(ctx, in(tx), change)
	}
}

func deliveryHandler(service Service, in func(pgx.Tx) app.Tx) consumer.Handler[*deliveriesv1.DeliveryEvent] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *deliveriesv1.DeliveryEvent) error {
		if event.GetDeliveryDriverNearby() == nil {
			return nil // the Order service turns the others into a status
		}
		caused, err := decode(meta, event)
		if err != nil {
			return err
		}
		return service.DriverNearby(ctx, in(tx), caused)
	}
}

func decode(meta consumer.Metadata, event consumer.Envelope) (domain.Event, error) {
	sent := event.GetMetadata()
	if err := sent.GetOccurredAt().CheckValid(); err != nil {
		return domain.Event{}, fmt.Errorf("%w: occurred_at: %w", consumer.ErrInvalid, err)
	}
	return domain.Event{
		ID:         meta.EventID,
		OrderID:    meta.OrderID,
		OccurredAt: sent.GetOccurredAt().AsTime(),
		Trace:      domain.Trace{Parent: sent.GetTraceparent(), State: sent.GetTracestate()},
	}, nil
}

// name turns ORDER_STATUS_PICKED_UP into "picked_up". It is empty for a value
// unspecified or not in the contract.
func name(prefix string, value protoreflect.Enum) string {
	known := value.Descriptor().Values().ByNumber(value.Number())
	if known == nil || value.Number() == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(string(known.Name()), prefix))
}
