package invariants_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	"github.com/samuka7abr/larica/internal/invariants"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const dlq = "orders.payment.dlq"

// system has the databases and topics that the checker reads, empty.
type system struct {
	t                *testing.T
	orders, payments *pgxpool.Pool
	kafka            *testenv.Kafka
	client           *kgo.Client
	checker          *invariants.Checker
	since            time.Time
}

// newSystem applies the migrations of the services from their files, so that a
// change of schema breaks these tests without them importing any service.
func newSystem(t *testing.T) *system {
	t.Helper()
	s := &system{t: t, orders: database(t, "../order/adapters/pg"),
		payments: database(t, "../payment/adapters/pg", "../payment/adapters/provider"), kafka: testenv.SharedKafka(t)}
	s.kafka.CreateTopics(t, "deliveries", dlq)
	s.client = s.kafka.Client(t)
	s.checker = invariants.New(s.orders, s.payments, s.kafka.Broker)
	// The broker is shared: messages of the earlier tests are older than this.
	s.since = time.Now()
	return s
}

func database(t *testing.T, sets ...string) *pgxpool.Pool {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := outbox.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	for _, directory := range sets {
		if err := postgres.Migrate(t.Context(), pool, strings.ReplaceAll(strings.Trim(directory, "./"), "/", "_"), os.DirFS(directory)); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func (s *system) exec(pool *pgxpool.Pool, sql string, arguments ...any) {
	s.t.Helper()
	if _, err := pool.Exec(s.t.Context(), sql, arguments...); err != nil {
		s.t.Fatal(err)
	}
}

// order creates an order in the status, known by Payment, and the approved
// operations of the provider with the keys "<operation>:<id>".
func (s *system) order(status string, operations ...string) uuid.UUID {
	s.t.Helper()
	id := uuid.New()
	s.exec(s.orders, `INSERT INTO orders (id, customer_id, restaurant_id, status, cancel_reason, payment_id,
		total_cents, pickup_latitude, pickup_longitude, dropoff_address, dropoff_latitude, dropoff_longitude,
		idempotency_key, request_hash, created_at, updated_at)
		VALUES ($1::uuid, 'customer', 'restaurant', $2, '', '', 100, 0, 0, 'Secret Street', 0, 0, $1::uuid::text, '', now(), now())`,
		id, status)
	s.exec(s.payments, `INSERT INTO payments VALUES ($1, gen_random_uuid(), 'customer', 100, 'approved', '', '', now(), now())`, id)
	for _, operation := range operations {
		s.operation(operation, id, true)
	}
	return id
}

// operation takes "charge", or "charge#2" for a second one of the same order.
func (s *system) operation(operation string, orderID uuid.UUID, approved bool) {
	s.t.Helper()
	kind, again, _ := strings.Cut(operation, "#")
	key := kind + ":" + orderID.String()
	if again != "" {
		key += ":" + again
	}
	s.exec(s.payments, "INSERT INTO simulated_provider_operations VALUES ($1, 'ref', 100, $2, '', now())", key, approved)
}

func (s *system) publish(topic string, orderID uuid.UUID, value []byte) {
	s.t.Helper()
	record := &kgo.Record{Topic: topic, Key: []byte(orderID.String()), Value: value}
	if err := s.client.ProduceSync(s.t.Context(), record).FirstErr(); err != nil {
		s.t.Fatal(err)
	}
}

func (s *system) nearby(orderID, eventID uuid.UUID) {
	s.t.Helper()
	value, err := proto.Marshal(&deliveriesv1.DeliveryEvent{
		Metadata: &commonv1.EventMetadata{EventId: eventID.String(), OrderId: orderID.String(), Type: "delivery.driver_nearby"},
		Payload: &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
			DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{},
		},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.publish("deliveries", orderID, value)
}

func (s *system) check(options invariants.Options) []string {
	s.t.Helper()
	options.Since = s.since
	report, err := s.checker.Check(s.t.Context(), options)
	if err != nil {
		s.t.Fatal(err)
	}
	return lines(report)
}

func lines(report invariants.Report) []string {
	var all []string
	for _, violation := range report.Violations {
		all = append(all, violation.String())
	}
	return all
}

// expect compares the violations, whatever their order.
func (s *system) expect(got []string, want ...string) {
	s.t.Helper()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		s.t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCleanStatePasses(t *testing.T) {
	s := newSystem(t)
	delivered := s.order("delivered", "charge")
	refunded := s.order("cancelled", "charge", "refund")
	declined := s.order("cancelled")
	s.operation("charge", declined, false)
	s.exec(s.orders, `INSERT INTO outbox (event_id, topic, key, payload, published_at)
		VALUES (gen_random_uuid(), 'orders', $1, '', now())`, delivered.String())
	// The relay may publish an event twice: it is still one notice.
	notice := uuid.New()
	s.nearby(delivered, notice)
	s.nearby(delivered, notice)

	s.expect(s.check(invariants.Options{Accepted: []uuid.UUID{delivered, refunded, declined}, RequireNearby: true}))

	groups, err := kadm.NewClient(s.client).ListGroups(t.Context())
	if err != nil || len(groups) != 0 {
		t.Errorf("the checker must not join a group: %v, %v", groups.Groups(), err)
	}
}

func TestAcceptedOrdersMustExistAndEnd(t *testing.T) {
	s := newSystem(t)
	preparing := s.order("preparing", "charge")
	missing := uuid.New()

	s.expect(s.check(invariants.Options{Accepted: []uuid.UUID{preparing, missing}}),
		preparing.String()+": still preparing, neither delivered nor cancelled",
		missing.String()+": accepted but missing from Order")
	// Without the list, an unfinished order is still found.
	s.expect(s.check(invariants.Options{}),
		preparing.String()+": still preparing, neither delivered nor cancelled")
}

func TestOneChargeAndOneRefund(t *testing.T) {
	s := newSystem(t)
	for name, test := range map[string]struct {
		status     string
		operations []string
		want       []string
	}{
		"two charges":              {"delivered", []string{"charge", "charge#2"}, []string{"charged 2 times"}},
		"refund when delivered":    {"delivered", []string{"charge", "refund"}, []string{"delivered and refunded"}},
		"delivered for free":       {"delivered", nil, []string{"delivered without a charge"}},
		"no refund when cancelled": {"cancelled", []string{"charge"}, []string{"cancelled and charged, without a refund"}},
		"two refunds":              {"cancelled", []string{"charge", "refund", "refund#2"}, []string{"refunded 2 times"}},
		"refund of nothing":        {"cancelled", []string{"refund"}, []string{"refunded without a charge"}},
		"cancelled for free":       {"cancelled", nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s.t = t
			s.exec(s.orders, "DELETE FROM orders")
			id := s.order(test.status, test.operations...)
			for i := range test.want {
				test.want[i] = id.String() + ": " + test.want[i]
			}
			s.expect(s.check(invariants.Options{}), test.want...)
		})
	}
}

// A charge still waiting in Kafka would arrive after the check had passed.
func TestOrderThatPaymentNeverSaw(t *testing.T) {
	s := newSystem(t)
	id := s.order("cancelled")
	s.exec(s.payments, "DELETE FROM payments")

	s.expect(s.check(invariants.Options{}), id.String()+": Payment has not processed the order")
}

func TestOneArrivalNotice(t *testing.T) {
	s := newSystem(t)
	twice := s.order("delivered", "charge")
	s.nearby(twice, uuid.New())
	s.nearby(twice, uuid.New())
	never := s.order("delivered", "charge")

	s.expect(s.check(invariants.Options{}), twice.String()+": 2 different delivery.driver_nearby events")
	s.expect(s.check(invariants.Options{RequireNearby: true}),
		twice.String()+": 2 different delivery.driver_nearby events",
		never.String()+": delivered without delivery.driver_nearby")
}

func TestNothingIsStuck(t *testing.T) {
	s := newSystem(t)
	old, letter := uuid.New(), uuid.New()
	s.publish(dlq, old, []byte("from before the test"))
	s.since = time.Now().Add(10 * time.Millisecond)
	testenv.Eventually(t, time.Second, func() error { // the timestamps have milliseconds
		if time.Now().Before(s.since) {
			return context.DeadlineExceeded
		}
		return nil
	})

	id := s.order("delivered", "charge")
	order, payment := uuid.New(), uuid.New()
	insert := "INSERT INTO outbox (event_id, topic, key, payload) VALUES ($1, $2, $3, '')"
	s.exec(s.orders, insert, order, "orders", id.String())
	s.exec(s.payments, insert, payment, "payments", id.String())
	s.publish(dlq, letter, []byte("Secret Street"))

	got := s.check(invariants.Options{})
	for i := range got { // the partition depends on the key
		got[i], _, _ = strings.Cut(got[i], ", partition")
	}
	s.expect(got,
		id.String()+": event "+order.String()+" for topic orders not published by Order",
		id.String()+": event "+payment.String()+" for topic payments not published by Payment",
		letter.String()+": message in "+dlq)
}

func TestWaitsForTheConditionToHold(t *testing.T) {
	s := newSystem(t)
	id := s.order("picked_up", "charge")
	options := invariants.Options{Since: s.since}

	retries := 0
	s.checker.Retrying = func(invariants.Report, error) {
		retries++
		s.exec(s.orders, "UPDATE orders SET status = 'delivered'")
	}
	report, err := s.checker.Wait(t.Context(), options, time.Minute)
	if err != nil || len(report.Violations) != 0 || report.Orders != 1 || retries != 1 {
		t.Fatalf("got %+v, %v after %d retries", report, err, retries)
	}

	// What never holds is reported when the time is over.
	s.checker.Retrying = nil
	s.exec(s.orders, "UPDATE orders SET status = 'picked_up'")
	report, err = s.checker.Wait(t.Context(), options, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s.expect(lines(report), id.String()+": still picked_up, neither delivered nor cancelled")
}
