package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const (
	patience = 60 * time.Second
	often    = 20 * time.Millisecond
)

var defaults = retention{outbox: 72 * time.Hour, processed: 14 * 24 * time.Hour}

func migrated(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()
	pool := testenv.Pool(t, url)
	if err := Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// fill adds n published events and n processed ones, all of them as old as age.
func fill(t *testing.T, pool *pgxpool.Pool, now time.Time, age time.Duration, n int) {
	t.Helper()
	at := now.Add(-age)
	_, err := pool.Exec(t.Context(), `INSERT INTO outbox (event_id, topic, key, payload, created_at, published_at)
		SELECT gen_random_uuid(), 't', 'k', '', $1, $1 FROM generate_series(1, $2::int)`, at, n)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(t.Context(), `INSERT INTO processed_events (event_id, processed_at)
		SELECT gen_random_uuid(), $1 FROM generate_series(1, $2::int)`, at, n)
	if err != nil {
		t.Fatal(err)
	}
}

func left(ctx context.Context, pool *pgxpool.Pool, outbox, processed int) error {
	var o, p int
	err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM outbox), (SELECT count(*) FROM processed_events)").Scan(&o, &p)
	if err == nil && (o != outbox || p != processed) {
		err = fmt.Errorf("outbox has %d rows and processed_events %d, want %d and %d", o, p, outbox, processed)
	}
	return err
}

// startCleanup returns a function that stops it and returns how it ended.
func startCleanup(t *testing.T, pool *pgxpool.Pool, now func() time.Time, interval time.Duration) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- clean(ctx, pool, defaults, now, interval) }()
	stop = sync.OnceValue(func() error { cancel(); return <-done })
	t.Cleanup(func() { _ = stop() })
	return stop
}

func TestOnlyWhatIsPastItsRetentionLeaves(t *testing.T) {
	t.Parallel()
	pool := migrated(t, testenv.Database(t))
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	fill(t, pool, now, defaults.outbox-time.Minute, 1)
	fill(t, pool, now, defaults.outbox+time.Minute, 1)
	fill(t, pool, now, defaults.processed-time.Minute, 1)
	fill(t, pool, now, defaults.processed+time.Minute, 1)
	// Waiting for Kafka for a year does not make an event disposable.
	_, err := pool.Exec(t.Context(), `INSERT INTO outbox (event_id, topic, key, payload, created_at)
		VALUES (gen_random_uuid(), 't', 'k', '', $1)`, now.AddDate(-1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}

	startCleanup(t, pool, func() time.Time { return now }, often)
	// Outbox: the recent published one and the pending one. Processed: all but
	// the one older than 14 days.
	testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 2, 3) })
	var pending int
	err = pool.QueryRow(t.Context(), "SELECT count(*) FROM outbox WHERE published_at IS NULL").Scan(&pending)
	if err != nil || pending != 1 {
		t.Fatalf("%d pending events left, %v", pending, err)
	}
}

func TestBacklogLeavesInBatchesOfAtMostAThousand(t *testing.T) {
	t.Parallel()
	pool := migrated(t, testenv.Database(t))
	now := time.Now()
	fill(t, pool, now, 30*24*time.Hour, 2500)
	// Each statement records how many rows it deleted.
	_, err := pool.Exec(t.Context(), `
		CREATE TABLE batches (of_table text, size int);
		CREATE FUNCTION record_batch() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN INSERT INTO batches SELECT TG_TABLE_NAME, count(*) FROM deleted; RETURN NULL; END $$;
		CREATE TRIGGER batch AFTER DELETE ON outbox REFERENCING OLD TABLE AS deleted
			FOR EACH STATEMENT EXECUTE FUNCTION record_batch();
		CREATE TRIGGER batch AFTER DELETE ON processed_events REFERENCING OLD TABLE AS deleted
			FOR EACH STATEMENT EXECUTE FUNCTION record_batch();`)
	if err != nil {
		t.Fatal(err)
	}
	counted := func(table string) float64 {
		return testenv.Metric(t, "larica_cleanup_deleted_rows_total", map[string]string{"table": table})
	}
	before := counted("outbox")

	// The clock is read once per pass: one pass empties the whole backlog.
	startCleanup(t, pool, func() time.Time { return now }, time.Hour)
	testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 0, 0) })

	for _, table := range []string{"outbox", "processed_events"} {
		var sizes string
		err := pool.QueryRow(t.Context(), `SELECT string_agg(size::text, ' ' ORDER BY size DESC)
			FROM batches WHERE of_table = $1 AND size > 0`, table).Scan(&sizes)
		if err != nil || sizes != "1000 1000 500" {
			t.Errorf("%s was deleted in batches of %q, %v", table, sizes, err)
		}
	}
	// Other tests add to the counter too.
	testenv.Eventually(t, patience, func() error {
		if got := counted("outbox") - before; got < 2500 {
			return fmt.Errorf("counted %v deleted rows", got)
		}
		return nil
	})
}

func TestInstancesCleaningTogetherDoNotWaitNorFail(t *testing.T) {
	pool := migrated(t, testenv.Database(t))
	logs := captureLogs(t)
	now := time.Now()
	fill(t, pool, now, 30*24*time.Hour, 3000)

	// Another instance is in the middle of a batch: its rows stay locked.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, lock := range []string{
		"SELECT id FROM outbox ORDER BY published_at, id LIMIT 100 FOR UPDATE",
		"SELECT event_id FROM processed_events ORDER BY processed_at, event_id LIMIT 100 FOR UPDATE",
	} {
		if _, err := tx.Exec(t.Context(), lock); err != nil {
			t.Fatal(err)
		}
	}

	clock := func() time.Time { return now }
	stopFirst, stopSecond := startCleanup(t, pool, clock, often), startCleanup(t, pool, clock, often)
	testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 100, 100) })
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 0, 0) })

	for _, stop := range []func() error{stopFirst, stopSecond} {
		if err := stop(); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}
	if logs.errors() != 0 {
		t.Errorf("errors were logged:\n%s", logs)
	}
}

type logBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

func (b *logBuffer) errors() int { return strings.Count(b.String(), "level=ERROR") }

// captureLogs replaces the default logger, so the test cannot be parallel.
func captureLogs(t *testing.T) *logBuffer {
	t.Helper()
	logs, previous := &logBuffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func TestDatabaseDownIsLoggedOncePerOutage(t *testing.T) {
	server, err := testenv.StartPostgres(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Terminate(context.Background()) })
	pool := migrated(t, server.URL("postgres", "postgres"))
	logs := captureLogs(t)
	var passes atomic.Int64
	now := time.Now()
	stop := startCleanup(t, pool, func() time.Time { passes.Add(1); return now }, often)

	for outage := 1; outage <= 2; outage++ {
		fill(t, pool, now, 30*24*time.Hour, 1)
		testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 0, 0) })
		if err := server.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		from := passes.Load()
		testenv.Eventually(t, patience, func() error {
			if tries := passes.Load() - from; tries < 10 {
				return fmt.Errorf("%d tries", tries)
			}
			return nil
		})
		// One per table.
		if got := logs.errors(); got != 2*outage {
			t.Fatalf("%d errors logged after outage %d:\n%s", got, outage, logs)
		}
		if err := server.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		testenv.Eventually(t, patience, func() error { return pool.Ping(t.Context()) })
	}

	fill(t, pool, now, 30*24*time.Hour, 1)
	testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 0, 0) })
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRunCleansTheDatabaseOfTheService(t *testing.T) {
	t.Parallel()
	pool, broker := migrated(t, testenv.Database(t)), testenv.SharedKafka(t)
	fill(t, pool, time.Now(), 15*24*time.Hour, 1)

	route := consumer.NewRoute(broker.Topic(t), consumer.Handler[*ordersv1.OrderEvent](nil))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Run(ctx, broker.Broker, "cleanup-"+uuid.NewString(), pool, route)
	}()
	t.Cleanup(func() { cancel(); <-done })
	testenv.Eventually(t, patience, func() error { return left(t.Context(), pool, 0, 0) })
}

func TestRetentionSettings(t *testing.T) {
	cases := map[string]struct {
		outbox, processed string
		want              retention
		refused           string
	}{
		"defaults":                   {want: defaults},
		"set":                        {outbox: "1h", processed: "192h", want: retention{time.Hour, 192 * time.Hour}},
		"processed below 8 days":     {processed: "191h59m", refused: "PROCESSED_EVENTS_RETENTION"},
		"processed not a duration":   {processed: "14d", refused: "PROCESSED_EVENTS_RETENTION"},
		"outbox without any time":    {outbox: "0s", refused: "OUTBOX_RETENTION"},
		"outbox of negative time":    {outbox: "-1h", refused: "OUTBOX_RETENTION"},
		"outbox that is not a value": {outbox: "soon", refused: "OUTBOX_RETENTION"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OUTBOX_RETENTION", c.outbox)
			t.Setenv("PROCESSED_EVENTS_RETENTION", c.processed)
			got, err := retentionFromEnv()
			if c.refused != "" {
				if err == nil || !strings.Contains(err.Error(), c.refused) {
					t.Fatalf("got %v, want an error about %s", err, c.refused)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestShortRetentionIsRefusedBeforeStarting(t *testing.T) {
	t.Setenv("KAFKA_BROKERS", "127.0.0.1:1")
	t.Setenv("DATABASE_URL", "postgres://127.0.0.1:1/none")
	t.Setenv("PROCESSED_EVENTS_RETENTION", "168h")

	ready := func() { t.Error("the service said it was ready") }
	for name, err := range map[string]error{
		"RunFromEnv": RunFromEnv(t.Context(), ready, "stub", Migrate),
		"Run":        Run(t.Context(), "127.0.0.1:1", "stub", nil),
	} {
		if err == nil || !strings.Contains(err.Error(), "PROCESSED_EVENTS_RETENTION") {
			t.Errorf("%s returned %v", name, err)
		}
	}
}
