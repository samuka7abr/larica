package consumer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
)

// ErrInvalid marks a message that will never succeed, however many times it is
// tried. A Consumer sends it to the dead letter topic, and a Reader skips it.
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
	topic     string
	decode    func(value []byte) (Metadata, apply, error)
	committed []func()
}

// AfterCommit returns the route calling wake once the transaction of an event
// that its handler worked on has committed, after the wakes that it already
// had. wake must not block.
func (r Route) AfterCommit(wake func()) Route {
	r.committed = append(slices.Clip(r.committed), wake)
	return r
}

type apply func(ctx context.Context, tx pgx.Tx) error

// NewRoute binds a topic to the handler of its envelope.
func NewRoute[E Envelope](topic string, handle Handler[E]) Route {
	return NewFilteredRoute(topic, func(E) bool { return true }, handle)
}

// NewFilteredRoute is NewRoute for a service that reads only some events of the
// topic. A valid event that is not wanted is committed to Kafka without ever
// reaching the database: it has no effect, so there is nothing to remember
// about it. A nil apply tells the consumer that.
func NewFilteredRoute[E Envelope](topic string, wanted func(E) bool, handle Handler[E]) Route {
	return Route{topic: topic, decode: func(value []byte) (Metadata, apply, error) {
		meta, event, err := decode[E](value)
		if err != nil || !wanted(event) {
			return meta, nil, err
		}
		return meta, func(ctx context.Context, tx pgx.Tx) error { return handle(ctx, tx, meta, event) }, nil
	}}
}

// decode returns the metadata together with the error, if it got that far.
func decode[E Envelope](value []byte) (meta Metadata, event E, err error) {
	event = event.ProtoReflect().New().Interface().(E)
	if err := proto.Unmarshal(value, event); err != nil {
		return meta, event, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	meta, err = validate(event)
	return meta, event, err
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
