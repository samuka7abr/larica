package outbox_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/samuka7abr/larica/internal/platform/kafka"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const patience = 60 * time.Second

func newOutbox(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := outbox.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// startRelay returns a function that stops the relay and waits for its end.
func startRelay(t *testing.T, pool *pgxpool.Pool, broker string) (stop func()) {
	t.Helper()
	client, err := kafka.NewClient(broker)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer client.Close()
		_ = outbox.NewRelay(pool, client).Run(ctx)
	}()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

// write stores one event per transaction and returns the IDs by key, in order.
func write(t *testing.T, pool *pgxpool.Pool, topic string, keys, perKey int) map[string][]string {
	t.Helper()
	written := map[string][]string{}
	for range perKey {
		for key := range keys {
			message := outbox.Message{EventID: uuid.New(), Topic: topic, Key: fmt.Sprintf("order-%d", key)}
			message.Payload = []byte(message.EventID.String())
			err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error { return outbox.Write(t.Context(), tx, message) })
			if err != nil {
				t.Fatal(err)
			}
			written[message.Key] = append(written[message.Key], message.EventID.String())
		}
	}
	return written
}

func pending(ctx context.Context, pool *pgxpool.Pool) error {
	var n int
	err := pool.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE published_at IS NULL").Scan(&n)
	if err == nil && n > 0 {
		err = fmt.Errorf("%d events are pending", n)
	}
	return err
}

func waitPublished(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	testenv.Eventually(t, patience, func() error { return pending(t.Context(), pool) })
}

// read returns every event ID in the topic by key, in order.
func read(t *testing.T, broker *testenv.Kafka, topic string) map[string][]string {
	t.Helper()
	// A marker in each partition tells where to stop.
	producer := broker.Client(t, kgo.RecordPartitioner(kgo.ManualPartitioner()))
	for partition := range int32(3) {
		if err := producer.ProduceSync(t.Context(), &kgo.Record{Topic: topic, Partition: partition}).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	consumer := broker.Client(t, kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	got := map[string][]string{}
	for markers := 0; markers < 3; {
		fetches := consumer.PollFetches(ctx)
		if err := fetches.Err(); err != nil {
			t.Fatal(err)
		}
		fetches.EachRecord(func(record *kgo.Record) {
			if record.Key == nil {
				markers++
				return
			}
			got[string(record.Key)] = append(got[string(record.Key)], string(record.Value))
		})
	}
	return got
}

func assertSame(t *testing.T, got, want map[string][]string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

// Losing a mark in a crash only publishes an event twice, so the relay does not
// make each batch wait for the disk. The event itself still does.
func TestMarkingDoesNotWaitForTheDisk(t *testing.T) {
	t.Parallel()
	pool, broker := newOutbox(t), testenv.SharedKafka(t)
	// A deferred trigger runs at the commit, and sees how it is going to be.
	_, err := pool.Exec(t.Context(), `
		CREATE TABLE commits (of text, setting text);
		CREATE FUNCTION note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO commits VALUES (TG_OP, current_setting('synchronous_commit'));
			RETURN NULL;
		END $$;
		CREATE CONSTRAINT TRIGGER note AFTER INSERT OR UPDATE ON outbox
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION note()`)
	if err != nil {
		t.Fatal(err)
	}
	write(t, pool, broker.Topic(t), 1, 1)
	startRelay(t, pool, broker.Broker)
	waitPublished(t, pool)

	var settings string
	err = pool.QueryRow(t.Context(), "SELECT string_agg(of || ' ' || setting, ', ' ORDER BY of) FROM commits").Scan(&settings)
	if err != nil || settings != "INSERT on, UPDATE off" {
		t.Fatalf("got %q, %v", settings, err)
	}
}

func TestEventsOfAnOrderKeepTheirOrder(t *testing.T) {
	t.Parallel()
	pool, broker := newOutbox(t), testenv.SharedKafka(t)
	topic := broker.Topic(t)
	startRelay(t, pool, broker.Broker)

	written := write(t, pool, topic, 7, 100)
	waitPublished(t, pool)
	assertSame(t, read(t, broker, topic), written)
}

func TestOnlyOneInstancePublishes(t *testing.T) {
	t.Parallel()
	pool, broker := newOutbox(t), testenv.SharedKafka(t)
	topic := broker.Topic(t)
	stopFirst := startRelay(t, pool, broker.Broker)
	stopSecond := startRelay(t, pool, broker.Broker)

	written := write(t, pool, topic, 5, 40)
	waitPublished(t, pool)
	assertSame(t, read(t, broker, topic), written)

	var holders int
	err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&holders)
	if err != nil || holders != 1 {
		t.Fatalf("%d instances hold the lock, %v", holders, err)
	}

	// Whichever is active, publishing goes on with either one alone.
	stopFirst()
	write(t, pool, topic, 1, 1)
	waitPublished(t, pool)
	startRelay(t, pool, broker.Broker)
	stopSecond()
	write(t, pool, topic, 1, 1)
	waitPublished(t, pool)
}

func TestCrashBeforeMarkingRepublishesTheSameEvent(t *testing.T) {
	t.Parallel()
	pool, broker := newOutbox(t), testenv.SharedKafka(t)
	topic := broker.Topic(t)
	// With the ack received, the relay fails to mark the event.
	_, err := pool.Exec(t.Context(), `
		CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused'; END $$;
		CREATE TRIGGER refuse BEFORE UPDATE ON outbox FOR EACH ROW EXECUTE FUNCTION refuse()`)
	if err != nil {
		t.Fatal(err)
	}
	eventID := write(t, pool, topic, 1, 1)["order-0"][0]
	stop := startRelay(t, pool, broker.Broker)
	consumer := broker.Client(t, kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if err := consumer.PollFetches(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	stop()
	if pending(t.Context(), pool) == nil {
		t.Fatal("the event was marked")
	}

	if _, err := pool.Exec(t.Context(), "DROP TRIGGER refuse ON outbox"); err != nil {
		t.Fatal(err)
	}
	startRelay(t, pool, broker.Broker)
	waitPublished(t, pool)
	copies := read(t, broker, topic)["order-0"]
	if len(copies) < 2 {
		t.Fatalf("published %d times, want at least 2", len(copies))
	}
	for _, id := range copies {
		if id != eventID {
			t.Fatalf("got event %s, want %s", id, eventID)
		}
	}
}

func TestKafkaOutageLosesNothing(t *testing.T) {
	t.Parallel()
	broker, err := testenv.StartKafka(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Terminate(context.Background()) })
	pool, topic := newOutbox(t), broker.Topic(t)
	startRelay(t, pool, broker.Broker)
	before := write(t, pool, topic, 3, 5)
	waitPublished(t, pool)

	if err := broker.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	during := write(t, pool, topic, 3, 5)
	if pending(t.Context(), pool) == nil {
		t.Fatal("events were marked while Kafka was down")
	}
	if err := broker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitPublished(t, pool)

	for key := range before {
		before[key] = append(before[key], during[key]...)
	}
	assertSame(t, firstCopies(read(t, broker, topic)), before)
}

// firstCopies is what a consumer that discards repeated events sees.
func firstCopies(events map[string][]string) map[string][]string {
	unique := map[string][]string{}
	seen := map[string]bool{}
	for key, ids := range events {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				unique[key] = append(unique[key], id)
			}
		}
	}
	return unique
}
