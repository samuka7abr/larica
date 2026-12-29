package invariants_test

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/invariants"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// system has the databases that the checker reads, empty.
type system struct {
	t                *testing.T
	orders, payments *pgxpool.Pool
	checker          *invariants.Checker
	since            time.Time
}

// newSystem applies the migrations of the services from their files, so that a
// change of schema breaks these tests without them importing any service.
func newSystem(t *testing.T) *system {
	t.Helper()
	s := &system{t: t, orders: database(t, "../order/postgres"),
		payments: database(t, "../payment/postgres", "../payment/simulator")}
	s.checker = invariants.New(s.orders, s.payments)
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
	s.expect(s.check(invariants.Options{Accepted: []uuid.UUID{delivered, refunded, declined}}))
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

func TestNothingIsStuckInAnOutbox(t *testing.T) {
	s := newSystem(t)
	id := s.order("delivered", "charge")
	order, payment := uuid.New(), uuid.New()
	insert := "INSERT INTO outbox (event_id, topic, key, payload) VALUES ($1, $2, $3, '')"
	s.exec(s.orders, insert, order, "orders", id.String())
	s.exec(s.payments, insert, payment, "payments", id.String())

	s.expect(s.check(invariants.Options{}),
		id.String()+": event "+order.String()+" for topic orders not published by Order",
		id.String()+": event "+payment.String()+" for topic payments not published by Payment")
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
