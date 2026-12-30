package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/samuka7abr/larica/internal/notification/adapters/pg"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/notification/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestTwoInstancesKeepTheOrderOfEachOrder(t *testing.T) {
	t.Parallel()
	pool, out := database(t), newOutbox()
	ids := make([]uuid.UUID, 30)
	for i := range ids {
		ids[i] = uuid.New()
		record(t, pool, ids[i], "alice", approved, accepted, pickedUp, completed)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var instances sync.WaitGroup
	for range 2 {
		instances.Go(func() { _ = app.NewSender(pg.NewQueue(pool), out, time.Now).Run(ctx) })
	}
	defer instances.Wait()
	defer cancel()
	testenv.Eventually(t, patience, func() error {
		var pending int
		err := pool.QueryRow(t.Context(), "SELECT count(*) FROM notifications WHERE state <> 'sent'").Scan(&pending)
		if err == nil && pending != 0 {
			err = context.DeadlineExceeded
		}
		return err
	})
	if out.repeats != 0 {
		t.Errorf("%d notices sent twice", out.repeats)
	}
	for _, id := range ids {
		equal(t, out.of(id), domain.PaymentApproved, domain.Accepted,
			domain.OutForDelivery, domain.Completed)
	}
}

func TestSendingStaysInTheTraceOfTheOrder(t *testing.T) {
	t.Parallel()
	pool, out, c := database(t), newOutbox(), &clock{at: now}
	var sent string
	out.after = func(ctx context.Context) { sent = trace.SpanContextFromContext(ctx).TraceID().String() }
	record(t, pool, uuid.New(), "alice", approved)
	drain(t, app.NewSender(pg.NewQueue(pool), out, c.now))
	if sent != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("got trace %q", sent)
	}
}

// Not parallel: it replaces the logger of the process.
func TestLogsNameTheOrderAndNeverTheCustomer(t *testing.T) {
	pool, out, c := database(t), newOutbox(), &clock{at: now}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	failed := false
	out.fail = func(domain.Message) error {
		if failed {
			return nil
		}
		failed = true
		return context.DeadlineExceeded
	}
	record(t, pool, uuid.New(), "customer-secret", pickedUp)
	id := uuid.New()
	record(t, pool, id, "customer-secret", pickedUp, domain.DriverNearby(), completed)
	sender := app.NewSender(pg.NewQueue(pool), out, c.now)
	drain(t, sender)
	c.add(time.Minute)
	drain(t, sender)

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) < 3 {
		t.Fatalf("got %d logs", len(lines))
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["order_id"] == nil || strings.Contains(line, "customer-secret") {
			t.Errorf("bad log: %s", line)
		}
	}
}
