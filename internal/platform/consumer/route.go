package consumer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
)

// ErrInvalid marks a message that will never succeed, however many times it is
// tried. It goes to the dead letter topic.
var ErrInvalid = errors.New("invalid message")

// errUnknownEvent marks an event added to the contract after this version of
// the service was built. It is skipped.
var errUnknownEvent = errors.New("unknown event")

// Envelope is the only message of a topic, as defined in proto/.
type Envelope interface {
	proto.Message
	GetMetadata() *commonv1.EventMetadata
}

// Metadata identifies a valid event.
type Metadata struct {
	EventID uuid.UUID
	OrderID uuid.UUID
	Type    string

	source *commonv1.EventMetadata // with the trace of whoever sent it
}

// Handler applies an event using tx, and only tx. It runs again after a
// temporary failure, always for a transaction that was rolled back.
type Handler[E Envelope] func(ctx context.Context, tx pgx.Tx, meta Metadata, event E) error

// Route decodes the messages of a topic and hands them to its handler.
type Route struct {
	topic  string
	decode func(value []byte) (Metadata, apply, error)
}

type apply func(ctx context.Context, tx pgx.Tx) error

// NewRoute binds a topic to the handler of its envelope.
func NewRoute[E Envelope](topic string, handle Handler[E]) Route {
	return Route{topic: topic, decode: func(value []byte) (Metadata, apply, error) {
		var zero E
		event := zero.ProtoReflect().New().Interface().(E)
		if err := proto.Unmarshal(value, event); err != nil {
			return Metadata{}, nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		meta, err := validate(event)
		if err != nil {
			return meta, nil, err
		}
		return meta, func(ctx context.Context, tx pgx.Tx) error { return handle(ctx, tx, meta, event) }, nil
	}}
}

func validate(event Envelope) (Metadata, error) {
	eventID, err := uuid.Parse(event.GetMetadata().GetEventId())
	if err != nil {
		return Metadata{}, fmt.Errorf("%w: event_id: %w", ErrInvalid, err)
	}
	orderID, err := uuid.Parse(event.GetMetadata().GetOrderId())
	if err != nil {
		return Metadata{}, fmt.Errorf("%w: order_id: %w", ErrInvalid, err)
	}
	meta := Metadata{EventID: eventID, OrderID: orderID, Type: event.GetMetadata().GetType(), source: event.GetMetadata()}

	message := event.ProtoReflect()
	payload := message.WhichOneof(message.Descriptor().Oneofs().ByName("payload"))
	if payload == nil {
		if len(message.GetUnknown()) > 0 {
			return meta, errUnknownEvent
		}
		return meta, fmt.Errorf("%w: no payload", ErrInvalid)
	}
	// The field payment_refund_requested carries "payment.refund_requested".
	if want := strings.Replace(string(payload.Name()), "_", ".", 1); meta.Type != want {
		return meta, fmt.Errorf("%w: type %q with the payload of %q", ErrInvalid, meta.Type, want)
	}
	return meta, nil
}
