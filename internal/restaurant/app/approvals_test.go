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
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	restaurantsv1 "github.com/samuka7abr/larica/gen/larica/events/restaurants/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/events"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

const (
	patience = 60 * time.Second
	// The demo menu comes with the migrations.
	demo = "burger-house"
)

var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

// fixture consumes a real topic into a real database. The clock is fixed, and
// each test has its own group and orders.
type fixture struct {
	t         *testing.T
	pool      *pgxpool.Pool
	approvals *app.Approvals
	producer  *kgo.Client
	group     string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	broker := testenv.SharedKafka(t)
	f := &fixture{
		t: t, pool: pool, producer: broker.Client(t),
		approvals: app.NewApprovals(pool, postgres.NewStore(pool), events.Encode, uuid.New, func() time.Time { return now }),
	}
	group := "restaurant-" + uuid.NewString()
	f.group = group
	broker.CreateTopics(t, events.OrdersTopic, consumer.DeadLetterTopic(events.OrdersTopic, group))
	c, err := consumer.New(broker.Broker, group, pool, events.Route(f.approvals))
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

func metadata(orderID uuid.UUID, eventType string) *commonv1.EventMetadata {
	return &commonv1.EventMetadata{
		EventId: uuid.NewString(), OrderId: orderID.String(), Type: eventType, Version: 1,
		OccurredAt: timestamppb.New(now),
	}
}

// requested asks a restaurant for two of each item, with left to answer.
func requested(orderID uuid.UUID, restaurantID string, left time.Duration, itemIDs ...string) *ordersv1.OrderEvent {
	items := make([]*ordersv1.OrderItem, len(itemIDs))
	for i, id := range itemIDs {
		items[i] = &ordersv1.OrderItem{
			MenuItemId: id, Name: id, Quantity: 2,
			UnitPrice: &commonv1.Money{CurrencyCode: "BRL", AmountCents: 100},
		}
	}
	return &ordersv1.OrderEvent{
		Metadata: metadata(orderID, "restaurant.approval_requested"),
		Payload: &ordersv1.OrderEvent_RestaurantApprovalRequested{RestaurantApprovalRequested: &ordersv1.RestaurantApprovalRequested{
			RestaurantId: restaurantID, Items: items, ExpiresAt: timestamppb.New(now.Add(left)),
		}},
	}
}

func changed(orderID uuid.UUID, current ordersv1.OrderStatus) *ordersv1.OrderEvent {
	return &ordersv1.OrderEvent{
		Metadata: metadata(orderID, "order.status_changed"),
		Payload: &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: &ordersv1.OrderStatusChanged{
			CustomerId: "alice", CurrentStatus: current,
		}},
	}
}

// send produces the events and waits for all of them to be consumed, including
// those that the restaurant does not read and leaves no record of.
func (f *fixture) send(sent ...*ordersv1.OrderEvent) {
	f.t.Helper()
	last := map[int32]int64{} // the offset after what was sent, by partition
	for _, event := range sent {
		value, err := proto.Marshal(event)
		if err != nil {
			f.t.Fatal(err)
		}
		record := &kgo.Record{Topic: events.OrdersTopic, Key: []byte(event.GetMetadata().GetOrderId()), Value: value}
		produced, err := f.producer.ProduceSync(f.t.Context(), record).First()
		if err != nil {
			f.t.Fatal(err)
		}
		last[produced.Partition] = produced.Offset + 1
	}
	testenv.Eventually(f.t, patience, func() error {
		committed, err := kadm.NewClient(f.producer).FetchOffsets(f.t.Context(), f.group)
		if err != nil {
			return err
		}
		for partition, end := range last {
			at, ok := committed.Lookup(events.OrdersTopic, partition)
			if !ok || at.At < end {
				return fmt.Errorf("partition %d is consumed up to %d, want %d", partition, at.At, end)
			}
		}
		return nil
	})
}

// states is "state reason" of the approvals of the order: at most one.
func (f *fixture) states(orderID uuid.UUID) []string {
	f.t.Helper()
	rows, err := f.pool.Query(f.t.Context(), "SELECT trim(state || ' ' || reason) FROM approvals WHERE order_id = $1", orderID)
	if err != nil {
		f.t.Fatal(err)
	}
	states, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		f.t.Fatal(err)
	}
	return states
}

// answers are the events of the order waiting in the outbox.
func (f *fixture) answers(orderID uuid.UUID) []*restaurantsv1.RestaurantEvent {
	f.t.Helper()
	rows, err := f.pool.Query(f.t.Context(),
		"SELECT payload FROM outbox WHERE topic = $1 AND key = $2 ORDER BY id", events.Topic, orderID.String())
	if err != nil {
		f.t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		f.t.Fatal(err)
	}
	answers := make([]*restaurantsv1.RestaurantEvent, len(payloads))
	for i, payload := range payloads {
		answers[i] = &restaurantsv1.RestaurantEvent{}
		if err := proto.Unmarshal(payload, answers[i]); err != nil {
			f.t.Fatal(err)
		}
	}
	return answers
}

func (f *fixture) assert(orderID uuid.UUID, state string, events int) {
	f.t.Helper()
	if got := f.states(orderID); !slices.Equal(got, []string{state}) {
		f.t.Fatalf("got approvals %v, want %q", got, state)
	}
	if got := f.answers(orderID); len(got) != events {
		f.t.Fatalf("got %d events, want %d: %v", len(got), events, got)
	}
}

func TestRepeatedRequestsAreOneApproval(t *testing.T) {
	f := newFixture(t)
	orderID := uuid.New()
	first := requested(orderID, demo, time.Minute, "classic-burger")
	f.send(first, first, requested(orderID, demo, time.Minute, "classic-burger"))
	f.assert(orderID, "pending", 0)
}

func TestWhatCannotBePreparedIsRejected(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		restaurant, item, state string
		reason                  restaurantsv1.RejectionReason
	}{
		"unknown item":       {demo, "no-such-item", "rejected item_unavailable", restaurantsv1.RejectionReason_REJECTION_REASON_ITEM_UNAVAILABLE},
		"unknown restaurant": {"no-such-place", "classic-burger", "rejected closed", restaurantsv1.RejectionReason_REJECTION_REASON_CLOSED},
	} {
		orderID := uuid.New()
		first := requested(orderID, c.restaurant, time.Minute, c.item)
		f.send(first, requested(orderID, c.restaurant, time.Minute, c.item))
		f.assert(orderID, c.state, 1)
		answer := f.answers(orderID)[0]
		if answer.GetMetadata().GetType() != "restaurant.rejected" ||
			answer.GetRestaurantRejected().GetRestaurantId() != c.restaurant ||
			answer.GetRestaurantRejected().GetReason() != c.reason {
			t.Errorf("%s: got %v", name, answer)
		}
	}

	// Too late: Order has already given up on it.
	late := uuid.New()
	f.send(requested(late, demo, 0, "no-such-item"))
	f.assert(late, "pending", 0)
}

func TestCancellations(t *testing.T) {
	f := newFixture(t)
	waiting, accepted, rejected, unknown := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	f.send(
		requested(waiting, demo, time.Minute, "classic-burger"),
		requested(accepted, demo, time.Minute, "classic-burger"),
		requested(rejected, demo, time.Minute, "no-such-item"),
	)
	if _, err := f.pool.Exec(t.Context(), "UPDATE approvals SET state = 'accepted' WHERE order_id = $1", accepted); err != nil {
		t.Fatal(err)
	}

	f.send(
		changed(waiting, ordersv1.OrderStatus_ORDER_STATUS_PREPARING),
		changed(unknown, ordersv1.OrderStatus_ORDER_STATUS_CANCELLED),
	)
	f.assert(waiting, "pending", 0)
	f.send(
		changed(waiting, ordersv1.OrderStatus_ORDER_STATUS_REFUNDING),
		changed(accepted, ordersv1.OrderStatus_ORDER_STATUS_CANCELLED),
		changed(rejected, ordersv1.OrderStatus_ORDER_STATUS_REFUNDING),
	)
	f.assert(waiting, "cancelled", 0)
	f.assert(accepted, "cancelled", 0)
	f.assert(rejected, "rejected item_unavailable", 1)
	if got := f.states(unknown); len(got) != 0 {
		t.Errorf("got %v for an order never asked about", got)
	}
}
