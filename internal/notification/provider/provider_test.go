package provider_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/notification"
	"github.com/samuka7abr/larica/internal/notification/provider"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func setup(t *testing.T, config provider.Config) (*provider.Simulator, *pgxpool.Pool) {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := provider.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	simulator, err := provider.New(pool, config)
	if err != nil {
		t.Fatal(err)
	}
	return simulator, pool
}

func delivered(t *testing.T, pool *pgxpool.Pool) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM simulated_provider_messages").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheSameNoticeIsDeliveredOnce(t *testing.T) {
	t.Parallel()
	simulator, pool := setup(t, provider.Config{})
	message := notification.Message{OrderID: uuid.New(), CustomerID: "alice", Kind: notification.Accepted, Text: "hi"}
	for range 2 {
		if err := simulator.Send(t.Context(), message); err != nil {
			t.Fatal(err)
		}
	}
	message.Kind = notification.Completed
	if err := simulator.Send(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	if got := delivered(t, pool); got != 2 {
		t.Fatalf("got %d deliveries, want 2", got)
	}
}

func TestAFailureDeliversNothing(t *testing.T) {
	t.Parallel()
	simulator, pool := setup(t, provider.Config{ErrorRate: 1})
	err := simulator.Send(t.Context(), notification.Message{OrderID: uuid.New(), Kind: notification.Accepted})
	if !errors.Is(err, provider.ErrUnavailable) || delivered(t, pool) != 0 {
		t.Fatalf("got %v and %d deliveries", err, delivered(t, pool))
	}
}

// A caller that gives up does not know what happened: the retry must not repeat.
func TestASlowAnswerIsStillADelivery(t *testing.T) {
	t.Parallel()
	simulator, pool := setup(t, provider.Config{Latency: time.Hour})
	message := notification.Message{OrderID: uuid.New(), Kind: notification.Accepted}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := simulator.Send(ctx, message); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if err := simulator.Send(t.Context(), message); err != nil || delivered(t, pool) != 1 {
		t.Fatalf("got %v and %d deliveries", err, delivered(t, pool))
	}
}

func TestRatesOutsideTheRangeAreRefused(t *testing.T) {
	t.Parallel()
	if _, err := provider.New(nil, provider.Config{ErrorRate: 1.5}); err == nil {
		t.Fatal("accepted a rate of 1.5")
	}
}
