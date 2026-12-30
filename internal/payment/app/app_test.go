package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	"github.com/samuka7abr/larica/internal/payment/adapters/pg"
	"github.com/samuka7abr/larica/internal/payment/adapters/provider"
	"github.com/samuka7abr/larica/internal/payment/app"
	"github.com/samuka7abr/larica/internal/payment/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// recorder remembers the keys sent to the real simulator.
type recorder struct {
	domain.Provider
	mu   sync.Mutex
	keys []string
}

func (r *recorder) Charge(ctx context.Context, key string, amountCents int64) (domain.Charge, error) {
	r.record(key)
	return r.Provider.Charge(ctx, key, amountCents)
}

func (r *recorder) Refund(ctx context.Context, key, reference string, amountCents int64) error {
	r.record(key)
	return r.Provider.Refund(ctx, key, reference, amountCents)
}

func (r *recorder) record(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keys = append(r.keys, key)
}

// calls returns the keys of an order. Other tests share the topic.
func (r *recorder) calls(orderID uuid.UUID) (keys []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range r.keys {
		if strings.HasSuffix(key, orderID.String()) {
			keys = append(keys, key)
		}
	}
	return keys
}

type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	provider *recorder
	service  *app.Service
	orderID  uuid.UUID
}

func newFixture(t *testing.T, config provider.Config) *fixture {
	t.Helper()
	url := testenv.Database(t)
	pool, providerPool := testenv.Pool(t, url), testenv.Pool(t, url)
	if err := errors.Join(pg.Migrate(t.Context(), pool), provider.Migrate(t.Context(), pool)); err != nil {
		t.Fatal(err)
	}
	real, err := provider.New(providerPool, config)
	if err != nil {
		t.Fatal(err)
	}
	provider := &recorder{Provider: real}
	return &fixture{t: t, pool: pool, provider: provider, service: app.NewService(provider, uuid.New, time.Now), orderID: uuid.New()}
}

func (f *fixture) inTx(action func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(f.t.Context(), f.pool, action)
}

func (f *fixture) charge() error {
	return f.inTx(func(tx pgx.Tx) error { return f.service.Charge(f.t.Context(), tx, f.orderID, "alice", 100) })
}

func (f *fixture) refund(cents int64) error {
	return f.inTx(func(tx pgx.Tx) error { return f.service.Refund(f.t.Context(), tx, f.orderID, cents) })
}

// published returns the events in the outbox.
func (f *fixture) published() []*paymentsv1.PaymentEvent {
	f.t.Helper()
	rows, err := f.pool.Query(f.t.Context(), "SELECT payload FROM outbox WHERE key = $1 ORDER BY id", f.orderID.String())
	if err != nil {
		f.t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		f.t.Fatal(err)
	}
	all := make([]*paymentsv1.PaymentEvent, len(payloads))
	for i, payload := range payloads {
		all[i] = &paymentsv1.PaymentEvent{}
		if err := proto.Unmarshal(payload, all[i]); err != nil {
			f.t.Fatal(err)
		}
	}
	return all
}

func (f *fixture) publishedTypes() (types []string) {
	f.t.Helper()
	for _, event := range f.published() {
		types = append(types, event.GetMetadata().GetType())
	}
	return types
}

// operations counts what the provider really did.
func (f *fixture) operations() (n int) {
	f.t.Helper()
	const query = "SELECT count(*) FROM simulated_provider_operations WHERE idempotency_key LIKE '%' || $1"
	if err := f.pool.QueryRow(f.t.Context(), query, f.orderID.String()).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) assertTypes(want ...string) {
	f.t.Helper()
	if got := f.publishedTypes(); fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("published %v, want %v", got, want)
	}
}

func TestDeclinedPayment(t *testing.T) {
	t.Parallel()
	f := newFixture(t, provider.Config{DeclineRate: 1})
	if err := f.charge(); err != nil {
		t.Fatal(err)
	}
	f.assertTypes("payment.declined")
	if f.published()[0].GetPaymentDeclined().GetReason() == paymentsv1.DeclineReason_DECLINE_REASON_UNSPECIFIED {
		t.Fatal("no reason")
	}
	if err := f.refund(100); !errors.Is(err, consumer.ErrInvalid) {
		t.Fatalf("refunded a declined payment: %v", err)
	}
}

func TestUnavailableProviderDeclinesWithoutCharging(t *testing.T) {
	t.Parallel()
	f := newFixture(t, provider.Config{ErrorRate: 1})
	if err := f.charge(); err != nil {
		t.Fatal(err)
	}
	f.assertTypes("payment.declined")
	reason := f.published()[0].GetPaymentDeclined().GetReason()
	if reason != paymentsv1.DeclineReason_DECLINE_REASON_PROVIDER_ERROR || f.operations() != 0 {
		t.Fatalf("got %s and %d operations", reason, f.operations())
	}
}

func TestSlowProviderIsAskedAgainWithTheSameKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t, provider.Config{Latency: time.Hour})
	if err := f.charge(); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, consumer.ErrInvalid) {
		t.Fatalf("got %v, want a temporary error", err)
	}
	f.assertTypes()
	if err := f.charge(); err != nil {
		t.Fatal(err)
	}
	f.assertTypes("payment.approved")
	if keys := f.provider.calls(f.orderID); len(keys) != 2 || keys[0] != keys[1] || f.operations() != 1 {
		t.Fatalf("keys %v made %d operations", keys, f.operations())
	}
}

func TestInvalidRefunds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, provider.Config{})
	if err := f.refund(100); !errors.Is(err, consumer.ErrInvalid) {
		t.Errorf("never charged: %v", err)
	}
	if err := f.charge(); err != nil {
		t.Fatal(err)
	}
	if err := f.refund(101); !errors.Is(err, consumer.ErrInvalid) {
		t.Errorf("other amount: %v", err)
	}
	f.assertTypes("payment.approved")
}
