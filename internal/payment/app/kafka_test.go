package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/payment/adapters/events"
	"github.com/samuka7abr/larica/internal/payment/adapters/pg"
	"github.com/samuka7abr/larica/internal/payment/adapters/provider"
	"github.com/samuka7abr/larica/internal/payment/domain"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const patience = 60 * time.Second

func (f *fixture) consume(broker *testenv.Kafka) {
	f.t.Helper()
	broker.CreateTopics(f.t, "orders", consumer.DeadLetterTopic("orders", "payment"))
	c, err := consumer.New(broker.Broker, "payment-"+f.orderID.String(), f.pool, events.Route(f.service, pg.In))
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
	f.t.Cleanup(func() { cancel(); <-done })
}

func (f *fixture) command(eventType string) *ordersv1.OrderEvent {
	event := &ordersv1.OrderEvent{Metadata: &commonv1.EventMetadata{
		EventId: uuid.NewString(), OrderId: f.orderID.String(), Type: eventType, Version: 1,
	}}
	amount := &commonv1.Money{AmountCents: 100, CurrencyCode: "BRL"}
	if eventType == "payment.requested" {
		event.Payload = &ordersv1.OrderEvent_PaymentRequested{PaymentRequested: &ordersv1.PaymentRequested{CustomerId: "alice", Amount: amount}}
	} else {
		event.Payload = &ordersv1.OrderEvent_PaymentRefundRequested{PaymentRefundRequested: &ordersv1.PaymentRefundRequested{Amount: amount}}
	}
	return event
}

func (f *fixture) send(broker *testenv.Kafka, commands ...*ordersv1.OrderEvent) {
	f.t.Helper()
	producer := broker.Client(f.t)
	for _, command := range commands {
		value, err := proto.Marshal(command)
		if err != nil {
			f.t.Fatal(err)
		}
		record := &kgo.Record{Topic: "orders", Key: []byte(f.orderID.String()), Value: value}
		if err := producer.ProduceSync(f.t.Context(), record).FirstErr(); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) waitProcessed(commands ...*ordersv1.OrderEvent) {
	f.t.Helper()
	ids := make([]string, len(commands))
	for i, command := range commands {
		ids[i] = command.GetMetadata().GetEventId()
	}
	testenv.Eventually(f.t, patience, func() error {
		var n int
		err := f.pool.QueryRow(f.t.Context(), "SELECT count(*) FROM processed_events WHERE event_id = ANY($1)", ids).Scan(&n)
		if err == nil && n != len(ids) {
			err = fmt.Errorf("%d events processed, want %d", n, len(ids))
		}
		return err
	})
}

func TestRepeatedCommandsMoveTheMoneyOnce(t *testing.T) {
	t.Parallel()
	broker := testenv.SharedKafka(t)
	f := newFixture(t, provider.Config{})
	f.consume(broker)

	charge, chargeAgain := f.command("payment.requested"), f.command("payment.requested")
	refund, refundAgain := f.command("payment.refund_requested"), f.command("payment.refund_requested")
	// Delivered twice, then requested again as another event.
	f.send(broker, charge, charge, chargeAgain, refund, refund, refundAgain)
	f.waitProcessed(charge, chargeAgain, refund, refundAgain)

	f.assertTypes("payment.approved", "payment.refunded")
	if n := f.operations(); n != 2 {
		t.Fatalf("the provider moved the money %d times, want 2", n)
	}
}

func TestCrashAfterTheProviderAnswered(t *testing.T) {
	t.Parallel()
	broker := testenv.SharedKafka(t)
	f := newFixture(t, provider.Config{})
	// The provider charges, and then the transaction cannot be finished. Only
	// for this order: one from another test could block the partition.
	_, err := f.pool.Exec(t.Context(), fmt.Sprintf(`
		CREATE FUNCTION crash() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'crash'; END $$;
		CREATE TRIGGER crash BEFORE INSERT ON outbox FOR EACH ROW WHEN (NEW.key = '%s') EXECUTE FUNCTION crash()`, f.orderID))
	if err != nil {
		t.Fatal(err)
	}
	f.consume(broker)
	charge := f.command("payment.requested")
	f.send(broker, charge)
	testenv.Eventually(t, patience, func() error {
		if n := len(f.provider.calls(f.orderID)); n < 2 {
			return fmt.Errorf("%d calls to the provider", n)
		}
		return nil
	})
	if _, err := f.pool.Exec(t.Context(), "DROP TRIGGER crash ON outbox"); err != nil {
		t.Fatal(err)
	}
	f.waitProcessed(charge)

	f.assertTypes("payment.approved")
	for _, key := range f.provider.calls(f.orderID) {
		if key != domain.ChargeKey(f.orderID) {
			t.Fatalf("got key %s", key)
		}
	}
	if n := f.operations(); n != 1 {
		t.Fatalf("charged %d times", n)
	}
}
