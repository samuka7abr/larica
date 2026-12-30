package consumer_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const (
	group    = "order"
	patience = 60 * time.Second
)

// fixture consumes approved payments, writing each one to the table effects.
type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	kafka    *testenv.Kafka
	producer *kgo.Client
	topic    string
	orderID  string
}

func newFixture(t *testing.T, databaseURL string) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: testenv.Pool(t, databaseURL), kafka: testenv.SharedKafka(t), orderID: uuid.NewString()}
	f.topic, f.producer = f.kafka.Topic(t), f.kafka.Client(t)
	f.kafka.CreateTopics(t, consumer.DeadLetterTopic(f.topic, group))
	if err := consumer.Migrate(t.Context(), f.pool); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), "CREATE TABLE effects (payment_id text CHECK (payment_id <> 'refused'))"); err != nil {
		t.Fatal(err)
	}
	return f
}

// start returns a function that stops the consumer and waits for its end.
func (f *fixture) start() (stop func()) {
	f.t.Helper()
	route := consumer.NewRoute(f.topic, func(ctx context.Context, tx pgx.Tx, _ consumer.Metadata, event *paymentsv1.PaymentEvent) error {
		_, err := tx.Exec(ctx, "INSERT INTO effects VALUES ($1)", event.GetPaymentApproved().GetPaymentId())
		return err
	})
	c, err := consumer.New(f.kafka.Broker, group, f.pool, route)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.Close()
		_ = c.Run(ctx)
	}()
	stop = func() { cancel(); <-done }
	f.t.Cleanup(stop)
	return stop
}

func (f *fixture) event(paymentID string) []byte {
	f.t.Helper()
	value, err := proto.Marshal(&paymentsv1.PaymentEvent{
		Metadata: &commonv1.EventMetadata{EventId: uuid.NewString(), OrderId: f.orderID, Type: "payment.approved", Version: 1},
		Payload:  &paymentsv1.PaymentEvent_PaymentApproved{PaymentApproved: &paymentsv1.PaymentApproved{PaymentId: paymentID}},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return value
}

// send uses one key, so every message is in the same partition.
func (f *fixture) send(values ...[]byte) {
	f.t.Helper()
	for _, value := range values {
		record := &kgo.Record{Topic: f.topic, Key: []byte(f.orderID), Value: value}
		if err := f.producer.ProduceSync(f.t.Context(), record).FirstErr(); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) waitEffects(want ...string) {
	f.t.Helper()
	testenv.Eventually(f.t, patience, func() error {
		rows, err := f.pool.Query(f.t.Context(), "SELECT payment_id FROM effects ORDER BY ctid")
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err == nil && fmt.Sprint(got) != fmt.Sprint(want) {
			err = fmt.Errorf("got effects %v, want %v", got, want)
		}
		return err
	})
}

func (f *fixture) deadLetters() int64 {
	f.t.Helper()
	offsets, err := kadm.NewClient(f.producer).ListEndOffsets(f.t.Context(), consumer.DeadLetterTopic(f.topic, group))
	if err != nil {
		f.t.Fatal(err)
	}
	var n int64
	offsets.Each(func(offset kadm.ListedOffset) { n += offset.Offset })
	return n
}

// committed returns how many messages of the topic the group has finished.
func (f *fixture) committed() (n int64) {
	f.t.Helper()
	offsets, err := kadm.NewClient(f.producer).FetchOffsetsForTopics(f.t.Context(), group, f.topic)
	if err != nil {
		f.t.Fatal(err)
	}
	offsets.Each(func(offset kadm.OffsetResponse) { n += max(offset.At, 0) })
	return n
}

func TestRepeatedMessageHasOneEffect(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	first := f.event("1")
	f.send(first, first)
	f.start()
	f.send(f.event("2"), first, f.event("3"))
	f.waitEffects("1", "2", "3")
}

func TestInvalidMessagesGoToTheDeadLetterTopic(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	f.start()
	// One cannot be decoded, the other is refused by the database.
	garbage := []byte("not protobuf")
	f.send(garbage, f.event("refused"), f.event("1"))
	f.waitEffects("1")

	reader := f.kafka.Client(t, kgo.ConsumeTopics(consumer.DeadLetterTopic(f.topic, group)),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	var letters []*kgo.Record
	for len(letters) < 2 {
		fetches := reader.PollFetches(ctx)
		if err := fetches.Err(); err != nil {
			t.Fatal(err)
		}
		letters = append(letters, fetches.Records()...)
	}
	if string(letters[0].Value) != string(garbage) || string(letters[0].Key) != f.orderID {
		t.Fatalf("the message was changed: %q", letters[0].Value)
	}
	headers := map[string]string{}
	for _, header := range letters[0].Headers {
		headers[header.Key] = string(header.Value)
	}
	if headers["dlq.topic"] != f.topic || headers["dlq.offset"] != "0" || headers["dlq.error"] == "" {
		t.Fatalf("got headers %v", headers)
	}
	testenv.Eventually(t, patience, func() error {
		if n := f.committed(); n != 3 {
			return fmt.Errorf("%d messages committed, want 3", n)
		}
		return nil
	})
	if n := testenv.Metric(t, "larica_dead_letters_total", map[string]string{"group": group, "topic": f.topic}); n != 2 {
		t.Fatalf("%v dead letters counted, want 2", n)
	}
}

func TestMessageWaitsForPostgres(t *testing.T) {
	t.Parallel()
	pg, err := testenv.StartPostgres(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	f := newFixture(t, pg.URL("postgres", "postgres"))
	f.start()
	f.send(f.event("1"))
	f.waitEffects("1")
	testenv.Eventually(t, patience, func() error {
		if f.committed() != 1 {
			return fmt.Errorf("the first message was not committed")
		}
		return nil
	})

	if err := pg.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.send(f.event("2"), f.event("3"))
	// Long enough for several attempts.
	deadline := time.After(3 * time.Second)
	for waiting := true; waiting; {
		select {
		case <-deadline:
			waiting = false
		case <-time.After(200 * time.Millisecond):
			if n := f.committed(); n != 1 {
				t.Fatalf("%d messages committed without a database", n)
			}
		}
	}
	if err := pg.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.waitEffects("1", "2", "3")
	if n := f.deadLetters(); n != 0 {
		t.Fatalf("%d messages in the dead letter topic", n)
	}
}

func TestRestartedConsumerContinues(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	stop := f.start()
	f.send(f.event("1"), f.event("2"))
	f.waitEffects("1", "2")
	stop()
	if n := f.committed(); n != 2 {
		t.Fatalf("%d messages committed at shutdown, want 2", n)
	}
	f.send(f.event("3"))
	f.start()
	f.waitEffects("1", "2", "3")
}

func TestWhatIsDoneBeforeAStuckEventIsCommitted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	// An error that goes away by trying again, for the second event only.
	_, err := f.pool.Exec(t.Context(), `CREATE FUNCTION stick() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'not yet'; END $$;
		CREATE TRIGGER stuck BEFORE INSERT ON effects FOR EACH ROW WHEN (NEW.payment_id = '2') EXECUTE FUNCTION stick()`)
	if err != nil {
		t.Fatal(err)
	}
	f.send(f.event("1"), f.event("2")) // both there when the consumer starts
	f.start()
	testenv.Eventually(t, patience, func() error {
		if n := f.committed(); n != 1 {
			return fmt.Errorf("%d messages committed, want 1", n)
		}
		return nil
	})
}

func TestStuckPartitionShowsInTheLag(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	waitLag := func(want float64) {
		t.Helper()
		testenv.Eventually(t, patience, func() error {
			if got := testenv.Metric(t, "larica_consumer_lag", map[string]string{"group": group, "topic": f.topic}); got != want {
				return fmt.Errorf("the lag is %v, want %v", got, want)
			}
			return nil
		})
	}
	// Without its table, the consumer tries the first message forever.
	if _, err := f.pool.Exec(t.Context(), "ALTER TABLE effects RENAME TO hidden"); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.send(f.event("1"), f.event("2"), f.event("3"))
	waitLag(3)
	if _, err := f.pool.Exec(t.Context(), "ALTER TABLE hidden RENAME TO effects"); err != nil {
		t.Fatal(err)
	}
	f.waitEffects("1", "2", "3")
	waitLag(0)
}

// A commit that waits for the disk costs milliseconds, and most events of a
// shared topic are meant for someone else.
func TestEventThatChangesNothingDoesNotWaitForTheDisk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	// A deferred trigger runs at the commit, and sees how it is going to be.
	_, err := f.pool.Exec(t.Context(), `
		CREATE TABLE commits (n serial, setting text);
		CREATE FUNCTION note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO commits (setting) VALUES (current_setting('synchronous_commit'));
			RETURN NULL;
		END $$;
		CREATE CONSTRAINT TRIGGER note AFTER INSERT ON processed_events
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION note()`)
	if err != nil {
		t.Fatal(err)
	}
	route := consumer.NewRoute(f.topic, func(ctx context.Context, tx pgx.Tx, _ consumer.Metadata, event *paymentsv1.PaymentEvent) error {
		var err error
		switch id := event.GetPaymentApproved().GetPaymentId(); id {
		case "ignored":
		case "read": // a handler that decides by what it finds, such as a lock
			err = tx.QueryRow(ctx, "SELECT count(*) FROM effects").Scan(new(int))
		default:
			_, err = tx.Exec(ctx, "INSERT INTO effects VALUES ($1)", id)
		}
		return err
	})
	c, err := consumer.New(f.kafka.Broker, group, f.pool, route)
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

	f.send(f.event("ignored"), f.event("read"), f.event("written"))

	f.waitEffects("written")
	rows, err := f.pool.Query(t.Context(), "SELECT setting FROM commits ORDER BY n")
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"off", "on", "on"}; !slices.Equal(got, want) {
		t.Fatalf("got synchronous_commit %v, want %v", got, want)
	}
}

// Most events of a shared topic are meant for someone else: they must cost
// nothing, and an invalid one is still set aside.
func TestEventThatIsNotWantedDoesNotReachTheDatabase(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	handled := 0 // one partition, so one goroutine
	route := consumer.NewFilteredRoute(f.topic,
		func(event *paymentsv1.PaymentEvent) bool {
			return event.GetPaymentApproved().GetPaymentId() != "unwanted"
		},
		func(ctx context.Context, tx pgx.Tx, _ consumer.Metadata, event *paymentsv1.PaymentEvent) error {
			handled++
			_, err := tx.Exec(ctx, "INSERT INTO effects VALUES ($1)", event.GetPaymentApproved().GetPaymentId())
			return err
		})
	c, err := consumer.New(f.kafka.Broker, group, f.pool, route)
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
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)

	f.send(f.event("unwanted"), []byte("not protobuf"), f.event("wanted"))

	f.waitEffects("wanted")
	testenv.Eventually(t, patience, func() error {
		if n := f.committed(); n != 3 {
			return fmt.Errorf("committed %d messages, want 3", n)
		}
		return nil
	})
	stop()
	var recorded int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM processed_events").Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if handled != 1 || recorded != 1 || f.deadLetters() != 1 {
		t.Fatalf("handled %d, recorded %d, dead letters %d, want 1 of each", handled, recorded, f.deadLetters())
	}
}

// The hook wakes whoever takes the work from there, so the work has to be there.
func TestAfterCommitRunsOnceTheEffectIsVisible(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	seen := make(chan int, 10)
	route := consumer.NewRoute(f.topic, func(ctx context.Context, tx pgx.Tx, _ consumer.Metadata, event *paymentsv1.PaymentEvent) error {
		_, err := tx.Exec(ctx, "INSERT INTO effects VALUES ($1)", event.GetPaymentApproved().GetPaymentId())
		return err
	}).AfterCommit(func() {
		var visible int // read by another connection
		if err := f.pool.QueryRow(context.Background(), "SELECT count(*) FROM effects").Scan(&visible); err != nil {
			visible = -1
		}
		seen <- visible
	})
	c, err := consumer.New(f.kafka.Broker, group, f.pool, route)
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

	first := f.event("1")
	f.send(first, first, f.event("2")) // the repeated one wakes nobody
	f.waitEffects("1", "2")
	for _, want := range []int{1, 2} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("the hook saw %d effects, want %d", got, want)
			}
		case <-time.After(patience):
			t.Fatal("the hook did not run")
		}
	}
}

// One event that keeps failing holds its partition, in order, and no other.
func TestStuckPartitionDoesNotHoldTheOthers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, testenv.Database(t))
	var down atomic.Bool
	var attempts atomic.Int32
	down.Store(true)
	route := consumer.NewRoute(f.topic, func(ctx context.Context, tx pgx.Tx, _ consumer.Metadata, event *paymentsv1.PaymentEvent) error {
		id := event.GetPaymentApproved().GetPaymentId()
		if id == "stuck" && down.Load() {
			attempts.Add(1)
			return errors.New("not yet")
		}
		_, err := tx.Exec(ctx, "INSERT INTO effects VALUES ($1)", id)
		return err
	})
	c, err := consumer.New(f.kafka.Broker, group, f.pool, route)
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
	producer := f.kafka.Client(t, kgo.RecordPartitioner(kgo.ManualPartitioner()))
	send := func(partition int32, id string) {
		t.Helper()
		record := &kgo.Record{Topic: f.topic, Partition: partition, Value: f.event(id)}
		if err := producer.ProduceSync(t.Context(), record).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}

	send(0, "stuck")
	send(0, "behind")
	testenv.Eventually(t, patience, func() error {
		if attempts.Load() == 0 {
			return errors.New("the stuck event was not tried")
		}
		return nil
	})
	send(1, "1")
	f.waitEffects("1")
	send(1, "2") // and it goes on being served
	f.waitEffects("1", "2")

	down.Store(false)
	f.waitEffects("1", "2", "stuck", "behind")
}
