package app_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/notification"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/notification/postgres"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// outbox is a provider that remembers what it was asked to send.
type outbox struct {
	mu    sync.Mutex
	keys  map[string]bool
	sent  map[uuid.UUID][]notification.Kind
	fail  func(notification.Message) error
	after func(context.Context)
	// Calls with a key already sent.
	repeats int
}

func newOutbox() *outbox {
	return &outbox{keys: map[string]bool{}, sent: map[uuid.UUID][]notification.Kind{}}
}

func (o *outbox) Send(ctx context.Context, m notification.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.fail != nil {
		if err := o.fail(m); err != nil {
			return err
		}
	}
	if key := m.OrderID.String() + string(m.Kind); !o.keys[key] {
		o.keys[key] = true
		o.sent[m.OrderID] = append(o.sent[m.OrderID], m.Kind)
	} else {
		o.repeats++
	}
	if o.after != nil {
		o.after(ctx)
	}
	return nil
}

func (o *outbox) of(id uuid.UUID) []notification.Kind {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.sent[id])
}

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

var (
	approved  = tells(notification.AwaitingRestaurant)
	accepted  = tells(notification.Preparing)
	pickedUp  = tells(notification.PickedUp)
	completed = tells(notification.Delivered)
)

func tells(status notification.Status) notification.Notice {
	n, _ := notification.ForStatus("", status, "")
	return n
}

// record stores notices as the consumer does. An empty customer means that the
// owner of the order is not known yet.
func record(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, customer string, notices ...notification.Notice) {
	t.Helper()
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if err := postgres.SaveOrder(t.Context(), tx, id, customer, now); err != nil {
			return err
		}
		for _, n := range notices {
			event := notification.Event{ID: uuid.New(), OrderID: id, OccurredAt: now,
				Trace: notification.Trace{Parent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}
			if _, err := postgres.AddNotice(t.Context(), tx, customer, event, n, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// drain sends until there is nothing due.
func drain(t *testing.T, sender *app.Sender) {
	t.Helper()
	for {
		found, err := sender.SendNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			return
		}
	}
}

func states(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		"SELECT kind || ':' || state FROM notifications WHERE order_id = $1 ORDER BY step", id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func equal[T comparable](t *testing.T, got []T, want ...T) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAFailingProviderIsRetriedWithBackoff(t *testing.T) {
	t.Parallel()
	pool, out, c, id := database(t), newOutbox(), &clock{at: now}, uuid.New()
	failures := 0
	out.fail = func(notification.Message) error {
		if failures == 8 {
			return nil
		}
		failures++
		return context.DeadlineExceeded
	}
	record(t, pool, id, "alice", approved)
	sender := app.NewSender(pool, out, c.now)

	for i, delay := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		drain(t, sender)
		c.add(delay*time.Second - time.Millisecond)
		drain(t, sender)
		if failures != i+1 {
			t.Fatalf("%d tries before the delay of %d was over, want %d", failures, delay, i+1)
		}
		c.add(time.Millisecond)
	}
	drain(t, sender)
	equal(t, out.of(id), notification.PaymentApproved)
	equal(t, states(t, pool, id), "payment_approved:sent")
}

func TestAFailureDoesNotHoldOtherOrders(t *testing.T) {
	t.Parallel()
	pool, out, c, stuck, fine := database(t), newOutbox(), &clock{at: now}, uuid.New(), uuid.New()
	out.fail = func(m notification.Message) error {
		if m.OrderID == stuck {
			return context.DeadlineExceeded
		}
		return nil
	}
	record(t, pool, stuck, "alice", approved)
	record(t, pool, fine, "bob", approved, accepted)
	drain(t, app.NewSender(pool, out, c.now))
	equal(t, out.of(fine), notification.PaymentApproved, notification.Accepted)
	equal(t, states(t, pool, stuck), "payment_approved:pending")
}

// A crash after the provider answered and before the notice was marked is a
// send that is tried again, with the same key.
func TestACrashBeforeTheMarkSendsOnce(t *testing.T) {
	t.Parallel()
	pool, out, c, id := database(t), newOutbox(), &clock{at: now}, uuid.New()
	record(t, pool, id, "alice", approved)

	ctx, crash := context.WithCancel(t.Context())
	out.after = func(context.Context) { crash() }
	if _, err := app.NewSender(pool, out, c.now).SendNext(ctx); err == nil {
		t.Fatal("marked after the crash")
	}
	equal(t, states(t, pool, id), "payment_approved:pending")

	out.after = nil
	sender := app.NewSender(pool, out, c.now)
	drain(t, sender) // still reserved by the instance that died
	equal(t, states(t, pool, id), "payment_approved:pending")
	c.add(app.Lease)
	drain(t, sender)
	equal(t, states(t, pool, id), "payment_approved:sent")
	equal(t, out.of(id), notification.PaymentApproved)
}

func TestOvertakenNoticesAreSkipped(t *testing.T) {
	t.Parallel()
	pool, out, c := database(t), newOutbox(), &clock{at: now}
	sender := app.NewSender(pool, out, c.now)

	late := uuid.New()
	record(t, pool, late, "alice", pickedUp)
	drain(t, sender)
	record(t, pool, late, "alice", accepted)
	drain(t, sender)
	equal(t, states(t, pool, late), "accepted:skipped", "out_for_delivery:sent")

	over := uuid.New() // nothing sent yet, but the order already ended
	record(t, pool, over, "alice", pickedUp, notification.DriverNearby(), completed)
	drain(t, sender)
	equal(t, states(t, pool, over), "out_for_delivery:sent", "driver_nearby:skipped", "delivered:sent")
}

func TestAnUnknownOwnerWaits(t *testing.T) {
	t.Parallel()
	pool, out, c, id := database(t), newOutbox(), &clock{at: now}, uuid.New()
	sender := app.NewSender(pool, out, c.now)
	record(t, pool, id, "", notification.DriverNearby())
	drain(t, sender)
	equal(t, out.of(id))
	record(t, pool, id, "alice")
	drain(t, sender)
	equal(t, out.of(id), notification.Arriving)
}

// The claim goes by the age of the notice, so that no order waits behind newer
// ones.
func TestTheOldestPendingNoticeGoesFirst(t *testing.T) {
	t.Parallel()
	pool, out, older, newer := database(t), newOutbox(), uuid.New(), uuid.New()
	record(t, pool, newer, "bob", approved)
	record(t, pool, older, "alice", approved)
	_, err := pool.Exec(t.Context(), "UPDATE notifications SET created_at = $1 WHERE order_id = $2",
		now.Add(-time.Minute), older)
	if err != nil {
		t.Fatal(err)
	}
	sender := app.NewSender(pool, out, (&clock{at: now}).now)
	if found, err := sender.SendNext(t.Context()); err != nil || !found {
		t.Fatalf("found %t, %v", found, err)
	}
	equal(t, out.of(older), notification.PaymentApproved)
	equal(t, out.of(newer))
}
