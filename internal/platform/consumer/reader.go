package consumer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/kafka"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Observer learns an event. There is no trying again: whatever its error, the
// message is counted as invalid and skipped.
type Observer[E Envelope] func(ctx context.Context, meta Metadata, event E) error

// View decodes the messages of a topic and shows them to its observer.
type View struct {
	topic string
	show  func(ctx context.Context, value []byte) (Metadata, error)
}

// NewView binds a topic to the observer of its envelope.
func NewView[E Envelope](topic string, observe Observer[E]) View {
	return View{topic: topic, show: func(ctx context.Context, value []byte) (Metadata, error) {
		meta, event, err := decode[E](value)
		if err != nil {
			return meta, err
		}
		return meta, observe(telemetry.Extract(ctx, meta.source), meta, event)
	}}
}

// Reader shows every message of its topics to every instance, for services that
// keep their state in memory. It has no consumer group: it starts from the past
// each time, commits nothing and has no dead letter topic.
type Reader struct {
	name   string
	since  time.Time
	client *kgo.Client
	views  map[string]View

	mu        sync.Mutex
	positions map[string]map[int32]int64 // the next offset of each partition
}

// NewReader creates a reader that starts from the messages sent at since. The
// name takes the place of the group in the metrics. It must be closed after Run
// returns.
func NewReader(brokers, name string, since time.Time, views ...View) (*Reader, error) {
	r := &Reader{name: name, since: since, views: map[string]View{}, positions: map[string]map[int32]int64{}}
	for _, view := range views {
		r.views[view.topic] = view
		r.positions[view.topic] = map[int32]int64{}
		skippedCounter.WithLabelValues(name, view.topic) // from zero, to show the first one
	}
	client, err := kafka.NewClient(brokers)
	if err != nil {
		return nil, err
	}
	r.client = client
	return r, nil
}

// Close disconnects from Kafka.
func (r *Reader) Close() { r.client.Close() }

// Run reads until ctx is done, one message at a time. It calls caughtUp once,
// after the last message that the topics had when it started. While Kafka is
// down, it waits. A partition added later shows in the lag, but is only read
// after a restart.
func (r *Reader) Run(ctx context.Context, caughtUp func()) error {
	admin := kadm.NewClient(r.client)
	missing, err := r.locate(ctx, admin)
	if err != nil {
		return err
	}
	var watching sync.WaitGroup
	defer watching.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watching.Go(func() { watchLag(ctx, func(ctx context.Context) error { return r.measureLag(ctx, admin) }) })

	ready := false
	for {
		if !ready && len(missing) == 0 {
			ready = true
			caughtUp()
		}
		fetches := r.client.PollRecords(ctx, maxPollRecords)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fetches.IsClientClosed() {
			return kgo.ErrClientClosed
		}
		logFetchErrors(ctx, fetches)
		fetches.EachRecord(func(record *kgo.Record) {
			r.read(ctx, record)
			// Every offset is a message, because no producer uses transactions.
			at := partition{record.Topic, record.Partition}
			if end, ok := missing[at]; ok && record.Offset+1 >= end {
				delete(missing, at)
			}
		})
	}
}

type partition struct {
	topic string
	id    int32
}

// locate chooses where to start, and returns the end of every partition that
// has something to read. It insists until Kafka answers and every topic exists.
func (r *Reader) locate(ctx context.Context, admin *kadm.Client) (map[partition]int64, error) {
	delay := backoff.Exponential{Min: minRetryDelay, Max: maxRetryDelay}
	for {
		missing, err := r.attemptLocate(ctx, admin)
		if err == nil {
			return missing, nil
		}
		slog.WarnContext(ctx, "topics not located, trying again", "error", err)
		if err := backoff.Wait(ctx, delay.Next()); err != nil {
			return nil, err
		}
	}
}

func (r *Reader) attemptLocate(ctx context.Context, admin *kadm.Client) (map[partition]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	ends, err := listed(admin.ListEndOffsets(ctx, r.topics()...))
	if err != nil {
		return nil, err
	}
	starts, err := listed(admin.ListOffsetsAfterMilli(ctx, r.since.UnixMilli(), r.topics()...))
	if err != nil {
		return nil, err
	}
	missing, from := map[partition]int64{}, map[string]map[int32]kgo.Offset{}
	r.mu.Lock()
	defer r.mu.Unlock()
	for topic, partitions := range ends {
		from[topic] = map[int32]kgo.Offset{}
		for id, end := range partitions {
			start := end.Offset
			// Without a recent message, Kafka answers with the end. By now that
			// may be after a message that has just arrived.
			if recent, ok := starts.Lookup(topic, id); ok && recent.Offset < end.Offset {
				start = recent.Offset
				missing[partition{topic, id}] = end.Offset
			}
			r.positions[topic][id] = start
			from[topic][id] = kgo.NewOffset().At(start)
		}
	}
	r.client.AddConsumePartitions(from)
	return missing, nil
}

// listed also fails if the offset of any partition is unknown.
func listed(offsets kadm.ListedOffsets, err error) (kadm.ListedOffsets, error) {
	if err == nil {
		err = offsets.Error()
	}
	if err != nil {
		return nil, fmt.Errorf("list offsets: %w", err)
	}
	return offsets, nil
}

func (r *Reader) read(ctx context.Context, record *kgo.Record) {
	meta, err := r.views[record.Topic].show(ctx, record.Value)
	// An unknown event is newer than this version of the service.
	if err != nil && !errors.Is(err, errUnknownEvent) {
		skippedCounter.WithLabelValues(r.name, record.Topic).Inc()
		log := slog.With("topic", record.Topic, "partition", record.Partition, "offset", record.Offset, "order_id", string(record.Key))
		if meta.EventID != uuid.Nil {
			log = log.With("event_id", meta.EventID)
		}
		log.ErrorContext(ctx, "invalid message skipped", "error", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.positions[record.Topic][record.Partition] = record.Offset + 1
}

func (r *Reader) measureLag(ctx context.Context, admin *kadm.Client) error {
	ends, err := listed(admin.ListEndOffsets(ctx, r.topics()...))
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for topic, partitions := range ends {
		var lag int64
		for id, end := range partitions {
			lag += max(end.Offset-r.positions[topic][id], 0)
		}
		lagGauge.WithLabelValues(r.name, topic).Set(float64(lag))
	}
	return nil
}

func (r *Reader) topics() []string {
	topics := make([]string, 0, len(r.views))
	for topic := range r.views {
		topics = append(topics, topic)
	}
	return topics
}
