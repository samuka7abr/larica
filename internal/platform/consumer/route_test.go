package consumer

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

func TestPermanentErrors(t *testing.T) {
	tests := map[string]struct {
		err  error
		want bool
	}{
		"none":                  {nil, false},
		"invalid message":       {errors.Join(errors.New("context"), ErrInvalid), true},
		"unknown error":         {errors.New("?"), false},
		"timeout":               {context.DeadlineExceeded, false},
		"check violation":       {&pgconn.PgError{Code: "23514"}, true},
		"value out of range":    {&pgconn.PgError{Code: "22003"}, true},
		"deadlock":              {&pgconn.PgError{Code: "40P01"}, false},
		"server shutting down":  {&pgconn.PgError{Code: "57P01"}, false},
		"too many connections":  {&pgconn.PgError{Code: "53300"}, false},
		"migration not applied": {&pgconn.PgError{Code: "42P01"}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := permanent(tt.err); got != tt.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}
