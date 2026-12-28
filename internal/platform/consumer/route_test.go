package consumer

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
)

func TestDecode(t *testing.T) {
	event := func(change func(*paymentsv1.PaymentEvent)) []byte {
		e := &paymentsv1.PaymentEvent{
			Metadata: &commonv1.EventMetadata{EventId: uuid.NewString(), OrderId: uuid.NewString(), Type: "payment.approved", Version: 1},
			Payload:  &paymentsv1.PaymentEvent_PaymentApproved{PaymentApproved: &paymentsv1.PaymentApproved{PaymentId: "p"}},
		}
		change(e)
		value, err := proto.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	fromTheFuture := event(func(e *paymentsv1.PaymentEvent) {
		e.Metadata.Type = "payment.disputed"
		e.Payload = nil
	})
	fromTheFuture = protowire.AppendTag(fromTheFuture, 99, protowire.BytesType)
	fromTheFuture = protowire.AppendString(fromTheFuture, "?")

	tests := map[string]struct {
		value []byte
		want  error
	}{
		"valid":          {event(func(*paymentsv1.PaymentEvent) {}), nil},
		"new event type": {fromTheFuture, errUnknownEvent},
		"garbage":        {[]byte("not protobuf"), ErrInvalid},
		"empty":          {nil, ErrInvalid},
		"no metadata":    {event(func(e *paymentsv1.PaymentEvent) { e.Metadata = nil }), ErrInvalid},
		"bad event ID":   {event(func(e *paymentsv1.PaymentEvent) { e.Metadata.EventId = "1" }), ErrInvalid},
		"bad order ID":   {event(func(e *paymentsv1.PaymentEvent) { e.Metadata.OrderId = "1" }), ErrInvalid},
		"no payload":     {event(func(e *paymentsv1.PaymentEvent) { e.Payload = nil }), ErrInvalid},
		"type mismatch":  {event(func(e *paymentsv1.PaymentEvent) { e.Metadata.Type = "payment.declined" }), ErrInvalid},
	}
	route := NewRoute("payments", func(context.Context, pgx.Tx, Metadata, *paymentsv1.PaymentEvent) error { return nil })
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := route.decode(tt.value); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}
