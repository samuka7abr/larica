package app_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/notification/adapters/events"
	"github.com/samuka7abr/larica/internal/notification/adapters/pg"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const patience = 60 * time.Second

var now = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

// fixture consumes real topics into a real database. The clock is fixed, and
// each test has its own group and order.
type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	broker   *testenv.Kafka
	group    string
	orderID  uuid.UUID
	producer *kgo.Client
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	broker := testenv.SharedKafka(t)
	f := &fixture{t: t, pool: pool, broker: broker, orderID: uuid.New(), producer: broker.Client(t)}
	f.group = "notification-" + f.orderID.String()
	broker.CreateTopics(t, events.OrdersTopic, events.DeliveriesTopic,
		consumer.DeadLetterTopic(events.OrdersTopic, f.group), consumer.DeadLetterTopic(events.DeliveriesTopic, f.group))

	service := app.NewNotices(app.DefaultMaxAge, func() time.Time { return now })
	c, err := consumer.New(broker.Broker, f.group, pool, events.Routes(service, pg.In)...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.Close()
		_ = c.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return f
}

func (f *fixture) metadata(eventType string, age time.Duration) *commonv1.EventMetadata {
	return &commonv1.EventMetadata{
		EventId: uuid.NewString(), OrderId: f.orderID.String(), Type: eventType, Version: 1,
		OccurredAt: timestamppb.New(now.Add(-age)), Traceparent: "parent", Tracestate: "state",
	}
}

func (f *fixture) status(previous, current ordersv1.OrderStatus, age time.Duration) *ordersv1.OrderEvent {
	return &ordersv1.OrderEvent{
		Metadata: f.metadata("order.status_changed", age),
		Payload: &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: &ordersv1.OrderStatusChanged{
			CustomerId: "alice", PreviousStatus: previous, CurrentStatus: current,
		}},
	}
}

func (f *fixture) nearby(age time.Duration) *deliveriesv1.DeliveryEvent {
	return &deliveriesv1.DeliveryEvent{
		Metadata: f.metadata("delivery.driver_nearby", age),
		Payload: &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
			DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{},
		},
	}
}

// send produces the events and waits for all of them to be consumed.
func (f *fixture) send(sent ...consumer.Envelope) {
	f.t.Helper()
	ids := make([]string, len(sent))
	for i, event := range sent {
		topic := events.OrdersTopic
		if _, ok := event.(*deliveriesv1.DeliveryEvent); ok {
			topic = events.DeliveriesTopic
		}
		value, err := proto.Marshal(event)
		if err != nil {
			f.t.Fatal(err)
		}
		f.produce(topic, value)
		ids[i] = event.GetMetadata().GetEventId()
	}
	testenv.Eventually(f.t, patience, func() error {
		var missing int
		err := f.pool.QueryRow(f.t.Context(), `SELECT count(*) FROM unnest($1::uuid[]) AS sent(id)
			WHERE NOT EXISTS (SELECT 1 FROM processed_events WHERE event_id = sent.id)`, ids).Scan(&missing)
		if err == nil && missing != 0 {
			err = fmt.Errorf("%d events not processed", missing)
		}
		return err
	})
}

func (f *fixture) produce(topic string, value []byte) {
	f.t.Helper()
	record := &kgo.Record{Topic: topic, Key: []byte(f.orderID.String()), Value: value}
	if err := f.producer.ProduceSync(f.t.Context(), record).FirstErr(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) column(query string) []string {
	f.t.Helper()
	rows, err := f.pool.Query(f.t.Context(), query, f.orderID)
	if err != nil {
		f.t.Fatal(err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		f.t.Fatal(err)
	}
	return values
}

func (f *fixture) assert(owner string, kinds ...string) {
	f.t.Helper()
	got := f.column("SELECT kind FROM notifications WHERE order_id = $1 ORDER BY step")
	if !slices.Equal(got, kinds) {
		f.t.Fatalf("got notices %v, want %v", got, kinds)
	}
	got = f.column("SELECT coalesce(customer_id, '') FROM orders WHERE order_id = $1")
	if !slices.Equal(got, []string{owner}) {
		f.t.Fatalf("got owner %v, want %q", got, owner)
	}
}

const (
	pendingPayment = ordersv1.OrderStatus_ORDER_STATUS_PENDING_PAYMENT
	awaiting       = ordersv1.OrderStatus_ORDER_STATUS_AWAITING_RESTAURANT
	preparing      = ordersv1.OrderStatus_ORDER_STATUS_PREPARING
)

func TestRepeatedEventsMakeOneNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	approved := f.status(pendingPayment, awaiting, 0)
	// Delivered twice, then told again as another event.
	f.send(approved, approved, f.status(pendingPayment, awaiting, 0), f.nearby(0), f.nearby(0))

	f.assert("alice", "payment_approved", "driver_nearby")
	got := f.column(`SELECT concat_ws('|', state, traceparent, tracestate, message)
		FROM notifications WHERE order_id = $1 ORDER BY step LIMIT 1`)
	if want := "pending|parent|state|Payment approved. Waiting for the restaurant to confirm your order."; got[0] != want {
		t.Fatalf("got %q, want %q", got[0], want)
	}
}

func TestNearbyWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.send(f.nearby(0))
	f.assert("", "driver_nearby")

	f.send(f.status(awaiting, preparing, 0))
	f.assert("alice", "accepted", "driver_nearby")
}

func TestOldEventsAreNotTold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// An old status still tells who owns the order: without that, the notice
	// of a recent event would wait forever.
	f.send(f.status(pendingPayment, awaiting, app.DefaultMaxAge+time.Second), f.nearby(2*app.DefaultMaxAge))
	f.assert("alice")

	f.send(f.status(awaiting, preparing, app.DefaultMaxAge))
	f.assert("alice", "accepted")
}

func TestANewOrderOnlyRecordsItsOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.send(f.status(0, pendingPayment, 0))
	f.assert("alice")
}

func TestInvalidMessagesAreSetAside(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.produce(events.OrdersTopic, []byte("not a message"))
	f.produce(events.DeliveriesTopic, []byte("not a message"))
	f.send(f.status(pendingPayment, awaiting, 0), f.nearby(0))
	f.assert("alice", "payment_approved", "driver_nearby")

	for _, topic := range []string{events.OrdersTopic, events.DeliveriesTopic} {
		reader := f.broker.Client(t, kgo.ConsumeTopics(consumer.DeadLetterTopic(topic, f.group)))
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		fetches := reader.PollFetches(ctx)
		if err := fetches.Err(); err != nil || fetches.NumRecords() == 0 {
			t.Fatalf("no dead letter for %s: %v", topic, err)
		}
	}
}
