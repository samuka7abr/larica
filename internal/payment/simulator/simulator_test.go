package simulator_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/payment"
	"github.com/samuka7abr/larica/internal/payment/simulator"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := simulator.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func newSimulator(t *testing.T, pool *pgxpool.Pool, config simulator.Config) *simulator.Simulator {
	t.Helper()
	s, err := simulator.New(pool, config)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func operations(t *testing.T, pool *pgxpool.Pool) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM simulated_provider_operations").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSameKeyReturnsTheFirstAnswer(t *testing.T) {
	pool := newPool(t)
	first, err := newSimulator(t, pool, simulator.Config{}).Charge(t.Context(), "k", 100)
	if err != nil || !first.Approved || first.Reference == "" {
		t.Fatalf("got %+v, %v", first, err)
	}
	// Even after a restart with other settings.
	restarted := newSimulator(t, pool, simulator.Config{DeclineRate: 1, ErrorRate: 1, Latency: time.Hour})
	second, err := restarted.Charge(t.Context(), "k", 100)
	if err != nil || second != first || operations(t, pool) != 1 {
		t.Fatalf("got %+v, %v, want %+v", second, err, first)
	}
}

func TestConcurrentCallsWithTheSameKey(t *testing.T) {
	pool := newPool(t)
	s := newSimulator(t, pool, simulator.Config{DeclineRate: 0.5})
	answers := make([]payment.Charge, 10)
	var wg sync.WaitGroup
	for i := range answers {
		wg.Go(func() {
			var err error
			if answers[i], err = s.Charge(t.Context(), "k", 100); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, answer := range answers {
		if answer != answers[0] {
			t.Fatalf("got different answers: %+v", answers)
		}
	}
	if n := operations(t, pool); n != 1 {
		t.Fatalf("charged %d times", n)
	}
}

func TestDecline(t *testing.T) {
	s := newSimulator(t, newPool(t), simulator.Config{DeclineRate: 1})
	charge, err := s.Charge(t.Context(), "k", 100)
	if err != nil || charge.Approved || charge.DeclineReason == "" {
		t.Fatalf("got %+v, %v", charge, err)
	}
}

func TestErrorDoesNothing(t *testing.T) {
	pool := newPool(t)
	s := newSimulator(t, pool, simulator.Config{ErrorRate: 1})
	if _, err := s.Charge(t.Context(), "c", 100); !errors.Is(err, payment.ErrUnavailable) {
		t.Errorf("Charge: %v", err)
	}
	if err := s.Refund(t.Context(), "r", "", 100); !errors.Is(err, payment.ErrUnavailable) {
		t.Errorf("Refund: %v", err)
	}
	if n := operations(t, pool); n != 0 {
		t.Errorf("%d operations were done", n)
	}
}

func TestTimeoutHidesAnOperationThatWasDone(t *testing.T) {
	pool := newPool(t)
	s := newSimulator(t, pool, simulator.Config{Latency: time.Hour})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := s.Charge(ctx, "k", 100); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if n := operations(t, pool); n != 1 {
		t.Fatalf("%d operations were done, want 1", n)
	}
	if charge, err := s.Charge(t.Context(), "k", 100); err != nil || !charge.Approved {
		t.Fatalf("got %+v, %v", charge, err)
	}
}

func TestInvalidRates(t *testing.T) {
	for _, config := range []simulator.Config{{DeclineRate: -0.1}, {ErrorRate: 1.1}} {
		if _, err := simulator.New(nil, config); err == nil {
			t.Errorf("accepted %+v", config)
		}
	}
}
