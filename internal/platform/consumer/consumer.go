// Package consumer applies Kafka events to the database exactly once, or shows
// them to a service that keeps its state in memory.
package consumer

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/kafka"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

const (
	maxPollRecords = 500
	// ordersAtOnce is how many orders of a partition are applied side by side.
	// One at a time, a partition only goes as fast as its round trips to the
	// database, and at 100 orders/s the backlog grew for as long as they came.
	ordersAtOnce = 4
	// applying bounds the transactions of the whole consumer, so that a backlog
	// leaves connections to whoever else shares the pool, such as an HTTP API.
	// It is more than ordersAtOnce, so that one partition cannot hold them all.
	applying       = 16
	attemptTimeout = 30 * time.Second
	commitTimeout  = 5 * time.Second
	// commitInterval is how often the offsets of what is done are sent to
	// Kafka. Whatever a crash loses of them is repeated, and skipped.
	commitInterval = 500 * time.Millisecond
	// maxFetchBytes is the most that one fetch brings from a partition, a few
	// hundred events. Without it, a partition with a backlog fills the next
	// poll alone, and the others wait while its events are applied.
	maxFetchBytes = 64 << 10
	// stuckAfter is how long the next poll waits for what the last one brought.
	// A partition still at work by then is set aside, so that an event that
	// keeps failing, or a provider that hangs, holds only its own partition.
	stuckAfter = 2 * time.Second
	// fetchMaxWait bounds how long a partition that was set aside waits to be
	// fetched again: a fetch already waiting for the others does not include it.
	fetchMaxWait  = 500 * time.Millisecond
	minRetryDelay = 100 * time.Millisecond
	maxRetryDelay = 5 * time.Second
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates the table of processed events.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return postgres.Migrate(ctx, pool, "consumer", migrations)
}

// Consumer reads topics as a consumer group. The group is the service name.
type Consumer struct {
	group  string
	pool   *pgxpool.Pool
	client *kgo.Client
	routes map[string]Route
	slots  chan struct{} // one for each attempt at work
}

// New creates a consumer that must be closed after Run returns.
func New(brokers, group string, pool *pgxpool.Pool, routes ...Route) (*Consumer, error) {
	c := &Consumer{group: group, pool: pool, routes: map[string]Route{}, slots: make(chan struct{}, applying)}
	topics := make([]string, len(routes))
	for i, route := range routes {
		topics[i] = route.topic
		c.routes[route.topic] = route
		deadLetterCounter.WithLabelValues(group, route.topic) // from zero, to show the first one
	}
	client, err := kafka.NewClient(brokers,
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topics...),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.AutoCommitMarks(),
		kgo.AutoCommitInterval(commitInterval),
		kgo.FetchMaxPartitionBytes(maxFetchBytes),
		kgo.FetchMaxWait(fetchMaxWait),
	)
	if err != nil {
		return nil, err
	}
	c.client = client
	return c, nil
}

// Close leaves the consumer group.
func (c *Consumer) Close() { c.client.Close() }

// DeadLetterTopic is where the group puts the invalid messages of a topic. The
// name includes the group so that each topic has a single producer.
func DeadLetterTopic(topic, group string) string { return topic + "." + group + ".dlq" }

// Run consumes until ctx is done. Partitions are processed in parallel, and so
// are the orders of a partition. The messages of one order, which have it as
// their key, are applied one by one, in the order they were published. A
// partition that takes long does not hold the others.
func (c *Consumer) Run(ctx context.Context) error {
	var watching sync.WaitGroup
	defer watching.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	admin := kadm.NewClient(c.client)
	watching.Go(func() { watchLag(ctx, func(ctx context.Context) error { return c.measureLag(ctx, admin) }) })
	// Also during shutdown, to avoid repeating what is already done.
	defer c.commit(context.WithoutCancel(ctx))
	// Runs first: the commit has what the partitions set aside have finished.
	var working sync.WaitGroup
	defer func() {
		cancel()
		working.Wait()
	}()

	for {
		// Everything that is buffered, so that every partition has its turn.
		fetches := c.client.PollFetches(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fetches.IsClientClosed() {
			return kgo.ErrClientClosed
		}
		logFetchErrors(ctx, fetches)

		var polled []*batch
		fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
			if len(partition.Records) == 0 {
				return
			}
			b := &batch{partition: map[string][]int32{partition.Topic: {partition.Partition}}, done: make(chan struct{})}
			polled = append(polled, b)
			working.Go(func() {
				defer b.finish(c.client)
				c.processPartition(ctx, partition.Records)
			})
		})
		c.await(ctx, polled)
	}
}

// batch is what one poll brought from a partition.
type batch struct {
	partition map[string][]int32
	done      chan struct{}

	mu            sync.Mutex
	finished, set bool // set aside: paused until finished
}

// await returns when every batch is finished, or after stuckAfter, having
// paused the partitions of those that are not. A paused partition is left out
// of the polls, so it never has two batches at work.
func (c *Consumer) await(ctx context.Context, batches []*batch) {
	waiting, cancel := context.WithTimeout(ctx, stuckAfter)
	defer cancel()
	for _, b := range batches {
		select {
		case <-b.done:
		case <-waiting.Done():
			b.setAside(ctx, c.client)
		}
	}
}

func (b *batch) setAside(ctx context.Context, client *kgo.Client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.finished || ctx.Err() != nil {
		return
	}
	b.set = true
	client.PauseFetchPartitions(b.partition)
	slog.WarnContext(ctx, "partition set aside until its events are applied", "partition", b.partition)
}

func (b *batch) finish(client *kgo.Client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.finished = true
	if b.set {
		client.ResumeFetchPartitions(b.partition)
	}
	close(b.done)
}

func logFetchErrors(ctx context.Context, fetches kgo.Fetches) {
	fetches.EachError(func(topic string, partition int32, err error) {
		slog.WarnContext(ctx, "fetch failed", "topic", topic, "partition", partition, "error", err)
	})
}

// processPartition stops early only when ctx is done. It marks each message,
// to be committed in the background, once it and all before it are done: a
// partition that gets stuck keeps what it did. A rebalance in the meantime is
// harmless: the new owner repeats the events, those of an order in the same
// order, and whoever comes second finds them in processed_events.
func (c *Consumer) processPartition(ctx context.Context, records []*kgo.Record) {
	var keys []string
	orders := map[string][]int{} // the positions of each key in records
	for i, record := range records {
		key := string(record.Key)
		if _, ok := orders[key]; !ok {
			keys = append(keys, key)
		}
		orders[key] = append(orders[key], i)
	}

	var mu sync.Mutex
	done, marked := make([]bool, len(records)), 0
	finish := func(i int) {
		mu.Lock()
		defer mu.Unlock()
		done[i] = true
		for ; marked < len(records) && done[marked]; marked++ {
			c.client.MarkCommitRecords(records[marked])
		}
	}

	var working sync.WaitGroup
	defer working.Wait()
	free := make(chan struct{}, ordersAtOnce)
	for _, key := range keys {
		free <- struct{}{}
		working.Go(func() {
			defer func() { <-free }()
			for _, i := range orders[key] {
				if err := c.process(ctx, records[i]); err != nil {
					return
				}
				finish(i)
			}
		})
	}
}

// commit sends what is marked and was not sent yet.
func (c *Consumer) commit(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, commitTimeout)
	defer cancel()
	if err := c.client.CommitMarkedOffsets(ctx); err != nil {
		slog.WarnContext(ctx, "offsets not committed, events will be repeated", "error", err)
	}
}

// process insists until the message is applied or in the dead letter topic. It
// fails only when ctx is done.
func (c *Consumer) process(ctx context.Context, record *kgo.Record) error {
	delay := backoff.Exponential{Min: minRetryDelay, Max: maxRetryDelay}
	for {
		// Not held while waiting to try again, which would starve the others.
		c.slots <- struct{}{}
		err := c.attempt(ctx, record)
		<-c.slots
		if err == nil {
			return nil
		}
		slog.WarnContext(ctx, "message not processed, trying again",
			"topic", record.Topic, "partition", record.Partition, "offset", record.Offset,
			"order_id", string(record.Key), "error", err)
		if err := backoff.Wait(ctx, delay.Next()); err != nil {
			return err
		}
	}
}

func (c *Consumer) attempt(ctx context.Context, record *kgo.Record) error {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	err := c.apply(ctx, record)
	if permanent(err) {
		return c.deadLetter(ctx, record, err)
	}
	return err
}

func (c *Consumer) apply(ctx context.Context, record *kgo.Record) (err error) {
	route := c.routes[record.Topic]
	meta, apply, err := route.decode(record.Value)
	if err == nil && apply == nil {
		return nil // an event of the topic that this service does not read
	}
	// One span per attempt, so that an event that is stuck shows up.
	ctx, span := telemetry.Start(telemetry.Extract(ctx, meta.source), c.group+" process "+meta.Type,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", record.Topic),
			attribute.String("messaging.consumer.group.name", c.group),
			attribute.String("event_id", meta.EventID.String()),
			attribute.String("order_id", meta.OrderID.String()),
		))
	defer func() { telemetry.End(span, err) }()
	if errors.Is(err, errUnknownEvent) {
		logSkipped(ctx, "unknown event skipped", meta)
		return nil
	}
	if err != nil {
		return err
	}
	worked := false
	err = pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		// A concurrent delivery of the same event waits here for this one.
		tag, err := tx.Exec(ctx, "INSERT INTO processed_events (event_id) VALUES ($1) ON CONFLICT DO NOTHING", meta.EventID)
		if err != nil {
			return fmt.Errorf("record event %s: %w", meta.EventID, err)
		}
		if tag.RowsAffected() == 0 {
			logSkipped(ctx, "repeated event skipped", meta)
			return nil
		}
		worked = true
		return apply(ctx, tx)
	})
	if err == nil && worked {
		for _, wake := range route.committed {
			wake()
		}
	}
	return err
}

// logSkipped builds its attributes only when there is something to log: every
// event passes by here.
func logSkipped(ctx context.Context, message string, meta Metadata) {
	slog.InfoContext(ctx, message, "event_id", meta.EventID, "order_id", meta.OrderID, "type", meta.Type)
}

// permanent tells if trying again is useless. When in doubt it is not: waiting
// is better than setting aside an event that could have been applied.
func permanent(err error) bool {
	if errors.Is(err, ErrInvalid) {
		return true
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code[:2] {
	case "22", "23": // the data itself is refused: out of range, constraint
		return true
	default:
		return false
	}
}

func (c *Consumer) deadLetter(ctx context.Context, record *kgo.Record, cause error) error {
	letter := &kgo.Record{
		Topic: DeadLetterTopic(record.Topic, c.group),
		Key:   record.Key,
		Value: record.Value,
		Headers: append(record.Headers,
			kgo.RecordHeader{Key: "dlq.topic", Value: []byte(record.Topic)},
			kgo.RecordHeader{Key: "dlq.partition", Value: []byte(strconv.Itoa(int(record.Partition)))},
			kgo.RecordHeader{Key: "dlq.offset", Value: []byte(strconv.FormatInt(record.Offset, 10))},
			kgo.RecordHeader{Key: "dlq.error", Value: []byte(cause.Error())},
		),
	}
	if err := c.client.ProduceSync(ctx, letter).FirstErr(); err != nil {
		return fmt.Errorf("send to %s: %w", letter.Topic, err)
	}
	deadLetterCounter.WithLabelValues(c.group, record.Topic).Inc()
	slog.ErrorContext(ctx, "invalid message set aside", "topic", letter.Topic, "order_id", string(record.Key), "error", cause)
	return nil
}
