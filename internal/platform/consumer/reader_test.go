package consumer_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	paymentsv1 "github.com/samuka7abr/larica/gen/larica/events/payments/v1"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const window = 24 * time.Hour

// reading is a reader of approved payments that remembers their IDs.
type reading struct {
	t        *testing.T
	name     string
	caughtUp chan struct{}

	mu   sync.Mutex
	seen []string
}

// startReader calls before, if there is one, when a payment arrives.
func startReader(t *testing.T, broker, topic string, before func(ctx context.Context, paymentID string) error) *reading {
	t.Helper()
	r := &reading{t: t, name: "reader-" + uuid.NewString(), caughtUp: make(chan struct{})}
	view := consumer.NewView(topic, func(ctx context.Context, _ consumer.Metadata, event *paymentsv1.PaymentEvent) error {
		id := event.GetPaymentApproved().GetPaymentId()
		if before != nil {
			if err := before(ctx, id); err != nil {
				return err
			}
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.seen = append(r.seen, id)
		return nil
	})
	reader, err := consumer.NewReader(broker, r.name, time.Now().Add(-window), view)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer reader.Close()
		_ = reader.Run(ctx, func() { close(r.caughtUp) }) // a second call would panic
	}()
	t.Cleanup(func() { cancel(); <-done })
	return r
}

func (r *reading) waitCaughtUp() {
	r.t.Helper()
	select {
	case <-r.caughtUp:
	case <-time.After(patience):
		r.t.Fatal("the reader did not catch up")
	}
}

func (r *reading) waitSeen(want ...string) {
	r.t.Helper()
	testenv.Eventually(r.t, patience, func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if got := slices.Sorted(slices.Values(r.seen)); !slices.Equal(got, want) {
			return fmt.Errorf("got %v, want %v", got, want)
		}
		return nil
	})
}

func (r *reading) metric(name, topic string) float64 {
	r.t.Helper()
	return testenv.Metric(r.t, name, map[string]string{"group": r.name, "topic": topic})
}

func payment(t *testing.T, topic, key, id string) *kgo.Record {
	t.Helper()
	value, err := proto.Marshal(&paymentsv1.PaymentEvent{
		Metadata: &commonv1.EventMetadata{EventId: uuid.NewString(), OrderId: key, Type: "payment.approved", Version: 1},
		Payload:  &paymentsv1.PaymentEvent_PaymentApproved{PaymentApproved: &paymentsv1.PaymentApproved{PaymentId: id}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &kgo.Record{Topic: topic, Key: []byte(key), Value: value}
}

func send(t *testing.T, producer *kgo.Client, records ...*kgo.Record) {
	t.Helper()
	if err := producer.ProduceSync(t.Context(), records...).FirstErr(); err != nil {
		t.Fatal(err)
	}
}

func TestEveryReaderSeesEveryMessage(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	topic, producer := kafka.Topic(t), kafka.Client(t)
	readers := []*reading{startReader(t, kafka.Broker, topic, nil), startReader(t, kafka.Broker, topic, nil)}
	var want []string
	for i := range 9 { // enough keys for more than one partition
		want = append(want, fmt.Sprint(i))
		send(t, producer, payment(t, topic, uuid.NewString(), fmt.Sprint(i)))
	}
	for _, reader := range readers {
		reader.waitSeen(want...)
	}
}

func TestCaughtUpAtTheEndSeenAtTheStart(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	// With a single key, the other partitions are empty.
	topic, producer, key := kafka.Topic(t), kafka.Client(t), uuid.NewString()
	send(t, producer, payment(t, topic, key, "1"), payment(t, topic, key, "2"))

	arrived, release := make(chan string), make(chan struct{})
	reader := startReader(t, kafka.Broker, topic, func(ctx context.Context, id string) error {
		select {
		case arrived <- id:
		case <-ctx.Done():
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	})
	step := func(id string) {
		t.Helper()
		select {
		case got := <-arrived:
			if got != id {
				t.Fatalf("got %s, want %s", got, id)
			}
		case <-time.After(patience):
			t.Fatalf("%s did not arrive", id)
		}
	}

	step("1")
	send(t, producer, payment(t, topic, key, "3")) // the end moves
	release <- struct{}{}
	step("2")
	select {
	case <-reader.caughtUp:
		t.Fatal("caught up before the last message")
	default:
	}
	release <- struct{}{}
	step("3")
	reader.waitCaughtUp() // with the third one still in progress
}

func TestEmptyTopicIsCaughtUp(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	startReader(t, kafka.Broker, kafka.Topic(t), nil).waitCaughtUp()
}

func TestReaderStartsAtTheWindow(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	topic, producer, key := kafka.Topic(t), kafka.Client(t), uuid.NewString()
	old := payment(t, topic, key, "old")
	old.Timestamp = time.Now().Add(-window - time.Hour)
	recent := payment(t, topic, key, "recent")
	recent.Timestamp = time.Now().Add(-window + time.Hour)
	send(t, producer, old)
	send(t, producer, recent)

	reader := startReader(t, kafka.Broker, topic, nil)
	reader.waitCaughtUp()
	reader.waitSeen("recent")
}

func TestReaderCountsAndSkipsInvalidMessages(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	topic, producer, key := kafka.Topic(t), kafka.Client(t), uuid.NewString()
	send(t, producer,
		&kgo.Record{Topic: topic, Key: []byte(key), Value: []byte("not protobuf")},
		payment(t, topic, key, "refused"),
		payment(t, topic, key, "1"),
	)
	reader := startReader(t, kafka.Broker, topic, func(_ context.Context, id string) error {
		if id == "refused" {
			return errors.New("refused")
		}
		return nil
	})
	reader.waitCaughtUp()
	reader.waitSeen("1")
	if n := reader.metric("larica_skipped_messages_total", topic); n != 2 {
		t.Fatalf("%v messages counted, want 2", n)
	}
}

func TestLagOfAReader(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	topic, producer, key := kafka.Topic(t), kafka.Client(t), uuid.NewString()
	send(t, producer, payment(t, topic, key, "1"), payment(t, topic, key, "2"))
	release := make(chan struct{})
	reader := startReader(t, kafka.Broker, topic, func(ctx context.Context, _ string) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	})
	waitLag := func(want float64) {
		t.Helper()
		testenv.Eventually(t, patience, func() error {
			if got := reader.metric("larica_consumer_lag", topic); got != want {
				return fmt.Errorf("the lag is %v, want %v", got, want)
			}
			return nil
		})
	}
	waitLag(2)
	close(release)
	waitLag(0)
}

func TestReaderWaitsForKafka(t *testing.T) {
	t.Parallel()
	kafka, err := testenv.StartKafka(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kafka.Terminate(context.Background()) })
	topic, producer, key := kafka.Topic(t), kafka.Client(t), uuid.NewString()
	send(t, producer, payment(t, topic, key, "1"))
	restart := func(meanwhile func()) {
		t.Helper()
		if err := kafka.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		meanwhile()
		if err := kafka.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	var reader *reading
	restart(func() { reader = startReader(t, kafka.Broker, topic, nil) })
	reader.waitCaughtUp()
	reader.waitSeen("1")
	restart(func() {})
	second := payment(t, topic, key, "2")
	testenv.Eventually(t, patience, func() error { return producer.ProduceSync(t.Context(), second).FirstErr() })
	reader.waitSeen("1", "2")
}

func TestFirstMessageOfAPartitionIsNotLost(t *testing.T) {
	t.Parallel()
	kafka := testenv.SharedKafka(t)
	producer := kafka.Client(t)
	for range 20 { // it may arrive at any point of the start of the reader
		topic := kafka.Topic(t)
		sent := make(chan error, 1)
		message := payment(t, topic, uuid.NewString(), "1")
		reader := startReader(t, kafka.Broker, topic, nil)
		go func() { sent <- producer.ProduceSync(t.Context(), message).FirstErr() }()
		reader.waitSeen("1")
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	}
}
