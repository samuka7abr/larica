// Package events is the border between the Payment service and Kafka.
package events

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	"github.com/samuka7abr/larica/internal/payment/app"
	"github.com/samuka7abr/larica/internal/payment/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Topic is written only by the Payment service.
const Topic = "payments"

const (
	ordersTopic = "orders"
	currency    = "BRL"
)

// Service handles the commands sent by Order.
type Service interface {
	Charge(ctx context.Context, tx app.Tx, orderID uuid.UUID, customerID string, amountCents int64) error
	Refund(ctx context.Context, tx app.Tx, orderID uuid.UUID, amountCents int64) error
}

// Route delivers the commands of the orders topic to the service.
// The in argument binds the storage to the transaction of each command.
func Route(service Service, in func(pgx.Tx) app.Tx) consumer.Route {
	return consumer.NewFilteredRoute(ordersTopic, wanted, handler(service, in))
}

// wanted tells the commands to Payment apart from the rest of the topic.
func wanted(event *ordersv1.OrderEvent) bool {
	switch event.GetPayload().(type) {
	case *ordersv1.OrderEvent_PaymentRequested, *ordersv1.OrderEvent_PaymentRefundRequested:
		return true
	}
	return false
}

func handler(service Service, in func(pgx.Tx) app.Tx) consumer.Handler[*ordersv1.OrderEvent] {
	return func(ctx context.Context, tx pgx.Tx, meta consumer.Metadata, event *ordersv1.OrderEvent) error {
		switch payload := event.GetPayload().(type) {
		case *ordersv1.OrderEvent_PaymentRequested:
			amount, err := cents(payload.PaymentRequested.GetAmount())
			if err != nil {
				return err
			}
			return service.Charge(ctx, in(tx), meta.OrderID, payload.PaymentRequested.GetCustomerId(), amount)
		case *ordersv1.OrderEvent_PaymentRefundRequested:
			amount, err := cents(payload.PaymentRefundRequested.GetAmount())
			if err != nil {
				return err
			}
			return permanent(service.Refund(ctx, in(tx), meta.OrderID, amount))
		default:
			return nil // meant for another service
		}
	}
}

// permanent sends to the dead letter topic what would fail again. Order asks
// for the charge first, and in the same partition, so a refund that does not
// match is never merely early.
func permanent(err error) error {
	if errors.Is(err, domain.ErrInvalidRefund) {
		return fmt.Errorf("%w: %w", consumer.ErrInvalid, err)
	}
	return err
}

func cents(money *commonv1.Money) (int64, error) {
	if money.GetAmountCents() <= 0 || money.GetCurrencyCode() != currency {
		return 0, fmt.Errorf("%w: amount %d %q", consumer.ErrInvalid, money.GetAmountCents(), money.GetCurrencyCode())
	}
	return money.GetAmountCents(), nil
}

// Encode returns the message that carries the event of a payment, and the trace
// of ctx.
func Encode(ctx context.Context, eventID, orderID uuid.UUID, at time.Time, event domain.Event) (outbox.Message, error) {
	envelope := &paymentsv1.PaymentEvent{Metadata: &commonv1.EventMetadata{
		EventId:    eventID.String(),
		Version:    1,
		OccurredAt: timestamppb.New(at),
		OrderId:    orderID.String(),
	}}
	telemetry.Inject(ctx, envelope.Metadata)

	switch e := event.(type) {
	case domain.Approved:
		envelope.Metadata.Type = "payment.approved"
		envelope.Payload = &paymentsv1.PaymentEvent_PaymentApproved{PaymentApproved: &paymentsv1.PaymentApproved{
			PaymentId: e.PaymentID.String(),
			Amount:    &commonv1.Money{AmountCents: e.AmountCents, CurrencyCode: currency},
		}}
	case domain.Declined:
		envelope.Metadata.Type = "payment.declined"
		envelope.Payload = &paymentsv1.PaymentEvent_PaymentDeclined{PaymentDeclined: &paymentsv1.PaymentDeclined{
			PaymentId: e.PaymentID.String(),
			Reason:    reason(e.Reason),
		}}
	case domain.Refunded:
		envelope.Metadata.Type = "payment.refunded"
		envelope.Payload = &paymentsv1.PaymentEvent_PaymentRefunded{PaymentRefunded: &paymentsv1.PaymentRefunded{
			PaymentId: e.PaymentID.String(),
			Amount:    &commonv1.Money{AmountCents: e.AmountCents, CurrencyCode: currency},
		}}
	default:
		return outbox.Message{}, fmt.Errorf("no contract for event %T", event)
	}

	value, err := proto.Marshal(envelope)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("encode %s: %w", envelope.Metadata.Type, err)
	}
	return outbox.Message{EventID: eventID, Topic: Topic, Key: orderID.String(), Payload: value}, nil
}

func reason(r domain.DeclineReason) paymentsv1.DeclineReason {
	switch r {
	case domain.DeclineInsufficientFunds:
		return paymentsv1.DeclineReason_DECLINE_REASON_INSUFFICIENT_FUNDS
	case domain.DeclineCardRefused:
		return paymentsv1.DeclineReason_DECLINE_REASON_CARD_REFUSED
	case domain.DeclineProviderError:
		return paymentsv1.DeclineReason_DECLINE_REASON_PROVIDER_ERROR
	default:
		return paymentsv1.DeclineReason_DECLINE_REASON_UNSPECIFIED
	}
}
