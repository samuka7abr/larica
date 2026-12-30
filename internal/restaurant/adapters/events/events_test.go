package events

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

type spy struct{ requested []domain.Approval }

func (s *spy) Requested(_ context.Context, _ app.Tx, approval domain.Approval) error {
	s.requested = append(s.requested, approval)
	return nil
}

func (s *spy) Cancelled(context.Context, app.Tx, uuid.UUID) error { return nil }

func TestInvalidRequestsAreNotApprovals(t *testing.T) {
	for name, spoil := range map[string]func(*ordersv1.RestaurantApprovalRequested){
		"no deadline":   func(r *ordersv1.RestaurantApprovalRequested) { r.ExpiresAt = nil },
		"no restaurant": func(r *ordersv1.RestaurantApprovalRequested) { r.RestaurantId = "" },
		"no items":      func(r *ordersv1.RestaurantApprovalRequested) { r.Items = nil },
	} {
		request := &ordersv1.RestaurantApprovalRequested{
			RestaurantId: "r", Items: []*ordersv1.OrderItem{{MenuItemId: "i"}},
			ExpiresAt: timestamppb.New(time.Now()),
		}
		spoil(request)
		service := &spy{}
		err := handler(service, func(pgx.Tx) app.Tx { return nil })(t.Context(), nil, consumer.Metadata{OrderID: uuid.New()}, &ordersv1.OrderEvent{
			Payload: &ordersv1.OrderEvent_RestaurantApprovalRequested{RestaurantApprovalRequested: request},
		})
		if !errors.Is(err, consumer.ErrInvalid) || len(service.requested) != 0 {
			t.Errorf("%s: got %v, %+v", name, err, service.requested)
		}
	}
}

func TestOnlyAnsweredApprovalsHaveAnEvent(t *testing.T) {
	for _, state := range []domain.ApprovalState{domain.Pending, domain.Cancelled} {
		if _, err := Encode(t.Context(), uuid.New(), domain.Approval{State: state}); err == nil {
			t.Errorf("%s: no error", state)
		}
	}
}

func TestOnlyApprovalsAndStatusesAreWanted(t *testing.T) {
	for name, test := range map[string]struct {
		event *ordersv1.OrderEvent
		want  bool
	}{
		"approval":  {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_RestaurantApprovalRequested{}}, true},
		"cancelled": {changedTo(ordersv1.OrderStatus_ORDER_STATUS_CANCELLED), true},
		"refunding": {changedTo(ordersv1.OrderStatus_ORDER_STATUS_REFUNDING), true},
		"preparing": {changedTo(ordersv1.OrderStatus_ORDER_STATUS_PREPARING), false},
		"charge":    {&ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_PaymentRequested{}}, false},
	} {
		if got := wanted(test.event); got != test.want {
			t.Errorf("%s: wanted = %v", name, got)
		}
	}
}

func changedTo(status ordersv1.OrderStatus) *ordersv1.OrderEvent {
	return &ordersv1.OrderEvent{Payload: &ordersv1.OrderEvent_OrderStatusChanged{
		OrderStatusChanged: &ordersv1.OrderStatusChanged{CurrentStatus: status},
	}}
}
