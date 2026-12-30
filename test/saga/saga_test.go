// Package saga_test runs every service in one process, against real Kafka and
// Postgres, and follows orders until the end.
package saga_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	deliveryevents "github.com/samuka7abr/larica/internal/delivery/adapters/events"
	deliverygrpcapi "github.com/samuka7abr/larica/internal/delivery/adapters/grpcapi"
	deliverypg "github.com/samuka7abr/larica/internal/delivery/adapters/pg"
	"github.com/samuka7abr/larica/internal/delivery/adapters/positions"
	deliveryapp "github.com/samuka7abr/larica/internal/delivery/app"
	deliverydomain "github.com/samuka7abr/larica/internal/delivery/domain"
	orderevents "github.com/samuka7abr/larica/internal/order/adapters/events"
	orderpg "github.com/samuka7abr/larica/internal/order/adapters/pg"
	"github.com/samuka7abr/larica/internal/order/adapters/restaurantclient"
	orderapp "github.com/samuka7abr/larica/internal/order/app"
	orderdomain "github.com/samuka7abr/larica/internal/order/domain"
	paymentevents "github.com/samuka7abr/larica/internal/payment/adapters/events"
	paymentpg "github.com/samuka7abr/larica/internal/payment/adapters/pg"
	"github.com/samuka7abr/larica/internal/payment/adapters/provider"
	paymentapp "github.com/samuka7abr/larica/internal/payment/app"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/redis"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/platform/worker"
	restaurantevents "github.com/samuka7abr/larica/internal/restaurant/adapters/events"
	restaurantgrpcapi "github.com/samuka7abr/larica/internal/restaurant/adapters/grpcapi"
	restaurantpg "github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
	restaurantapp "github.com/samuka7abr/larica/internal/restaurant/app"
	restaurantdomain "github.com/samuka7abr/larica/internal/restaurant/domain"
	simulatorapp "github.com/samuka7abr/larica/internal/simulator/app"
	simulatordomain "github.com/samuka7abr/larica/internal/simulator/domain"
)

const patience = 60 * time.Second

type config struct {
	declineRate, rejectRate float64
	noDrivers               bool
}

type system struct {
	t         *testing.T
	broker    *testenv.Kafka
	orders    *orderapp.Service
	orderDB   *pgxpool.Pool
	paymentDB *pgxpool.Pool
	menu      *restaurantapp.Menu
}

// start runs the four services until the end of the test. The topics and the
// consumer groups are shared, so these tests cannot run in parallel.
func start(t *testing.T, c config) *system {
	t.Helper()
	s := &system{t: t, broker: testenv.SharedKafka(t)}
	for topic, groups := range map[string][]string{
		"orders":      {"payment", "restaurant", "delivery"},
		"payments":    {"order"},
		"restaurants": {"order"},
		"deliveries":  {"order"},
	} {
		s.broker.CreateTopics(t, topic)
		for _, group := range groups {
			s.broker.CreateTopics(t, consumer.DeadLetterTopic(topic, group))
		}
	}

	s.orderDB = s.database(orderpg.Migrate)
	store := orderpg.NewStore(s.orderDB, uuid.New)
	timeouts := orderdomain.Timeouts{Payment: patience, Restaurant: patience, Delivery: patience}
	s.orders = orderapp.NewService(store, s.restaurant(c), timeouts, uuid.New, time.Now)
	saga := orderapp.NewSaga(store, timeouts, time.Now)
	s.run("order", s.orderDB, orderevents.Routes(saga, store.In)...)

	s.paymentDB = s.database(paymentpg.Migrate)
	if err := provider.Migrate(t.Context(), s.paymentDB); err != nil {
		t.Fatal(err)
	}
	provider, err := provider.New(testenv.Pool(t, s.paymentDB.Config().ConnString()), provider.Config{DeclineRate: c.declineRate})
	if err != nil {
		t.Fatal(err)
	}
	s.run("payment", s.paymentDB, paymentevents.Route(paymentapp.NewService(provider, uuid.New, time.Now), paymentpg.In))

	s.delivery(c)
	return s
}

// restaurant runs the service with the restaurants answering by themselves,
// and returns the client that Order asks for the prices.
func (s *system) restaurant(c config) *restaurantclient.Catalog {
	s.t.Helper()
	pool := s.database(restaurantpg.Migrate)
	approvals := restaurantapp.NewApprovals(restaurantpg.NewStore(pool), uuid.New, time.Now)
	s.run("restaurant", pool, restaurantevents.Route(approvals, restaurantpg.In))
	s.background(restaurantapp.NewAutoAnswer(approvals, 0, c.rejectRate).Run)

	tokens, err := auth.NewTokens(rand.Text()+rand.Text(), auth.Service, time.Now)
	if err != nil {
		s.t.Fatal(err)
	}
	s.menu = restaurantapp.NewMenu(restaurantpg.NewStore(pool))
	address, listening := testenv.FreeAddress(s.t), make(chan struct{})
	s.background(func(ctx context.Context) error {
		return rpc.Serve(ctx, address, tokens, restaurantgrpcapi.Register(s.menu), func() { close(listening) })
	})
	select {
	case <-listening:
	case <-time.After(patience):
		s.t.Fatal("the restaurant does not listen")
	}
	client, err := restaurantclient.Dial(address, tokens)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = client.Close() })
	return client
}

// delivery runs the service and the simulated drivers, which talk to it over
// gRPC, as in the local environment.
func (s *system) delivery(c config) {
	s.t.Helper()
	client, err := redis.Open(testenv.SharedRedis(s.t).URL())
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = client.Close() })
	// The drivers of the previous test would still look free.
	if err := client.FlushAll(s.t.Context()).Err(); err != nil {
		s.t.Fatal(err)
	}
	tokens, err := auth.NewTokens(rand.Text()+rand.Text(), auth.Driver, time.Now)
	if err != nil {
		s.t.Fatal(err)
	}
	file, err := simulatordomain.Load()
	if err != nil {
		s.t.Fatal(err)
	}

	simulated := simulatorapp.Config{
		Address: testenv.FreeAddress(s.t), Tokens: tokens, Routes: file, Drivers: 3,
		Speedup: 400, Interval: 100 * time.Millisecond, Now: time.Now, Seed: 1,
	}
	timeouts := deliverydomain.Timeouts{Search: patience, Pickup: patience}
	if c.noDrivers {
		simulated.Drivers, timeouts.Search = 0, time.Second
	}
	pool := s.database(deliverypg.Migrate)
	deliveries := deliveryapp.NewService(deliverypg.NewStore(pool), timeouts, uuid.New, time.Now)
	index := positions.NewIndex(client)
	assigner := deliveryapp.NewAssigner(deliveries, index)
	tracker := deliveryapp.NewTracker(deliveries, index, 30*simulated.Speedup*2)
	s.run("delivery", pool, deliveryevents.Route(deliveries, deliverypg.In))
	s.background(func(ctx context.Context) error { return assigner.Run(ctx, 50*time.Millisecond) })
	s.background(func(ctx context.Context) error { return tracker.Run(ctx, 50*time.Millisecond) })
	s.background(func(ctx context.Context) error {
		return rpc.Serve(ctx, simulated.Address, tokens, deliverygrpcapi.Register(deliveries, tracker), func() {})
	})
	s.background(func(ctx context.Context) error { return simulatorapp.Run(ctx, simulated, func() {}) })
}

func (s *system) database(migrate func(context.Context, *pgxpool.Pool) error) *pgxpool.Pool {
	s.t.Helper()
	pool := testenv.Pool(s.t, testenv.Database(s.t))
	if err := migrate(s.t.Context(), pool); err != nil {
		s.t.Fatal(err)
	}
	return pool
}

func (s *system) run(group string, pool *pgxpool.Pool, routes ...consumer.Route) {
	s.background(func(ctx context.Context) error { return worker.Run(ctx, s.broker.Broker, group, pool, routes...) })
}

// background runs a task until the end of the test.
func (s *system) background(task func(context.Context) error) {
	ctx, cancel := context.WithCancel(s.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = task(ctx)
	}()
	s.t.Cleanup(func() { cancel(); <-done })
}

func (s *system) create(ctx context.Context) uuid.UUID {
	s.t.Helper()
	created, err := s.orders.Create(ctx, "alice", uuid.NewString(), orderapp.CreateOrder{
		RestaurantID: "burger-house",
		Items:        []orderapp.ItemChoice{{MenuItemID: "classic-burger", Quantity: 1}},
		Dropoff: orderdomain.Address{
			Text: "Rua Augusta, 100", Location: orderdomain.Location{Latitude: -23.55, Longitude: -46.66},
		},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return created.ID
}

func (s *system) waitFinal(id uuid.UUID) {
	s.t.Helper()
	testenv.Eventually(s.t, patience, func() error {
		o, err := s.orders.Get(s.t.Context(), "alice", id)
		if err == nil && !o.Status.Final() {
			err = fmt.Errorf("order is still %s", o.Status)
		}
		return err
	})
}

// history returns the statuses announced for the order.
func (s *system) history(id uuid.UUID) (statuses []string, reason string) {
	s.t.Helper()
	rows, err := s.orderDB.Query(s.t.Context(), "SELECT payload FROM outbox WHERE key = $1 ORDER BY id", id.String())
	if err != nil {
		s.t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		s.t.Fatal(err)
	}
	for _, payload := range payloads {
		event := &ordersv1.OrderEvent{}
		if err := proto.Unmarshal(payload, event); err != nil {
			s.t.Fatal(err)
		}
		if changed := event.GetOrderStatusChanged(); changed != nil {
			statuses = append(statuses, changed.GetCurrentStatus().String()[len("ORDER_STATUS_"):])
			reason = changed.GetCancellationReason().String()[len("CANCELLATION_REASON_"):]
		}
	}
	return statuses, reason
}

func TestSaga(t *testing.T) {
	tests := []struct {
		name       string
		config     config
		history    string
		reason     string
		operations int // of the payment provider
	}{
		{
			"happy path", config{},
			"[PENDING_PAYMENT AWAITING_RESTAURANT PREPARING DRIVER_ASSIGNED PICKED_UP DELIVERED]",
			"UNSPECIFIED", 1,
		},
		{
			"payment declined", config{declineRate: 1},
			"[PENDING_PAYMENT CANCELLED]",
			"PAYMENT_DECLINED", 1, // the refused charge, and no refund
		},
		{
			"restaurant rejected", config{rejectRate: 1},
			"[PENDING_PAYMENT AWAITING_RESTAURANT REFUNDING CANCELLED]",
			"RESTAURANT_REJECTED", 2,
		},
		{
			"no driver available", config{noDrivers: true},
			"[PENDING_PAYMENT AWAITING_RESTAURANT PREPARING REFUNDING CANCELLED]",
			"NO_DRIVER_AVAILABLE", 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := start(t, tt.config)
			id := s.create(t.Context())
			s.waitFinal(id)

			history, reason := s.history(id)
			if fmt.Sprint(history) != tt.history || reason != tt.reason {
				t.Errorf("got %v (%s), want %s (%s)", history, reason, tt.history, tt.reason)
			}
			var operations int
			err := s.paymentDB.QueryRow(t.Context(), "SELECT count(*) FROM simulated_provider_operations").Scan(&operations)
			if err != nil || operations != tt.operations {
				t.Errorf("the provider did %d operations, want %d, %v", operations, tt.operations, err)
			}
		})
	}
}

// The order keeps the price it was created with.
func TestANewPriceIsOnlyForTheNextOrder(t *testing.T) {
	s := start(t, config{})
	total := func(id uuid.UUID) int64 {
		o, err := s.orders.Get(t.Context(), "alice", id)
		if err != nil {
			t.Fatal(err)
		}
		return o.TotalCents
	}
	before := s.create(t.Context())
	old := total(before)
	burger := restaurantdomain.Item{ID: "classic-burger", Name: "Classic burger", PriceCents: old + 100, Available: true}
	if err := s.menu.SaveItem(t.Context(), "burger-house", burger); err != nil {
		t.Fatal(err)
	}
	after := s.create(t.Context())
	s.waitFinal(before)
	s.waitFinal(after)
	if total(before) != old || total(after) != old+100 {
		t.Errorf("got totals %d and %d, want %d and %d", total(before), total(after), old, old+100)
	}
}

func TestTheWholeSagaIsOneTrace(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(trace.NewTracerProvider(trace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	s := start(t, config{})

	ctx, request := telemetry.Start(t.Context(), "request")
	id := s.create(ctx)
	request.End()
	s.waitFinal(id)

	// The span ends right after the commit that made the order final.
	testenv.Eventually(t, patience, func() error {
		groups := map[string]bool{}
		for _, span := range recorder.Ended() {
			attributes := attribute.NewSet(span.Attributes()...)
			orderID, _ := attributes.Value("order_id")
			if orderID.AsString() != id.String() {
				continue
			}
			if span.SpanContext().TraceID() != request.SpanContext().TraceID() {
				t.Fatalf("%s is in another trace", span.Name())
			}
			group, _ := attributes.Value("messaging.consumer.group.name")
			groups[group.AsString()] = true
		}
		if len(groups) != 4 {
			return fmt.Errorf("the trace has only %v", groups)
		}
		return nil
	})
}

func TestDriverNearbyIsNotADeadLetter(t *testing.T) {
	s := start(t, config{})
	id := s.create(t.Context())
	s.waitFinal(id)
	before, _ := s.history(id)
	deadLetters := func() float64 {
		return testenv.Metric(t, "larica_dead_letters_total", map[string]string{"group": "order", "topic": "deliveries"})
	}
	alreadyDead := deadLetters()

	nearby := &deliveriesv1.DeliveryEvent{
		Metadata: &commonv1.EventMetadata{EventId: uuid.NewString(), OrderId: id.String(), Type: "delivery.driver_nearby", Version: 1},
		Payload: &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{
			DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{DeliveryId: uuid.NewString()},
		},
	}
	// The order leaves no record of it, so a late reply follows in the same
	// partition: once that one is recorded, this one has been read.
	eventID := uuid.NewString()
	late := &deliveriesv1.DeliveryEvent{
		Metadata: &commonv1.EventMetadata{EventId: eventID, OrderId: id.String(), Type: "delivery.completed", Version: 1},
		Payload: &deliveriesv1.DeliveryEvent_DeliveryCompleted{
			DeliveryCompleted: &deliveriesv1.DeliveryCompleted{DeliveryId: uuid.NewString()},
		},
	}
	for _, event := range []*deliveriesv1.DeliveryEvent{nearby, late} {
		value, err := proto.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		record := &kgo.Record{Topic: deliveryevents.Topic, Key: []byte(id.String()), Value: value}
		if err := s.broker.Client(t).ProduceSync(t.Context(), record).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}

	testenv.Eventually(t, patience, func() error {
		if deadLetters() != alreadyDead {
			t.Fatal("the event is a dead letter")
		}
		var processed bool
		err := s.orderDB.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM processed_events WHERE event_id = $1)", eventID).Scan(&processed)
		if err == nil && !processed {
			err = errors.New("event not processed yet")
		}
		return err
	})
	if after, _ := s.history(id); !slices.Equal(after, before) {
		t.Errorf("the order went from %v to %v", before, after)
	}
}

func TestOnlyRefundsCountAsCompensation(t *testing.T) {
	entered := func(status orderdomain.Status) float64 {
		return testenv.Metric(t, "larica_order_transitions_total", map[string]string{"status": string(status)})
	}
	finished := func() float64 { return testenv.Metric(t, "larica_saga_duration_seconds", nil) }
	for _, tt := range []struct {
		name    string
		config  config
		refunds float64
	}{
		{"payment declined", config{declineRate: 1}, 0},
		{"restaurant rejected", config{rejectRate: 1}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := start(t, tt.config)
			refunds, created, durations := entered(orderdomain.StatusRefunding), entered(orderdomain.StatusPendingPayment), finished()
			s.waitFinal(s.create(t.Context()))
			if got := entered(orderdomain.StatusRefunding) - refunds; got != tt.refunds {
				t.Errorf("%v orders refunded, want %v", got, tt.refunds)
			}
			if got := entered(orderdomain.StatusPendingPayment) - created; got != 1 {
				t.Errorf("%v orders created, want 1", got)
			}
			if got := finished() - durations; got != 1 {
				t.Errorf("%v durations, want 1", got)
			}
		})
	}
}
