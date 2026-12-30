package events

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/payment/app"
	"github.com/samuka7abr/larica/internal/payment/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
)

func TestOnlyTheCommandsToPaymentAreWanted(t *testing.T) {
	for name, test := range map[string]struct {
		event *ordersv1.OrderEvent
		want  bool
	}{
		"charge":   {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRequested{}}, true},
		"refund":   {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRefundRequested{}}, true},
		"status":   {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_OrderStatusChanged{}}, false},
		"delivery": {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_DeliveryRequested{}}, false},
	} {
		if got := wanted(test.event); got != test.want {
			t.Errorf("%s: wanted = %v", name, got)
		}
	}
}

// refunder is a service whose refunds end as told.
type refunder struct {
	Service
	err error
}

func (r refunder) Refund(context.Context, app.Tx, uuid.UUID, int64) error { return r.err }

func TestOnlyAnImpossibleRefundIsSetAside(t *testing.T) {
	refund := &ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRefundRequested{
		PaymentRefundRequested: &ordersv1.PaymentRefundRequested{Amount: &commonv1.Money{AmountCents: 1, CurrencyCode: currency}},
	}}
	for name, test := range map[string]struct {
		err  error
		want bool
	}{
		"impossible refund": {fmt.Errorf("%w: the order was never charged", domain.ErrInvalidRefund), true},
		"provider down":     {domain.ErrUnavailable, false},
		"no answer in time": {context.DeadlineExceeded, false},
		"done":              {nil, false},
	} {
		handle := handler(refunder{err: test.err}, func(pgx.Tx) app.Tx { return nil })
		got := handle(t.Context(), nil, consumer.Metadata{OrderID: uuid.New()}, refund)
		if errors.Is(got, consumer.ErrInvalid) != test.want || !errors.Is(got, test.err) {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
