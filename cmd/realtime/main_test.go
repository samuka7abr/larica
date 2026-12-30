package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	ordersv1 "github.com/samuka7abr/larica/gen/larica/events/orders/v1"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/realtime/adapters/events"
)

const patience = 60 * time.Second

var secret = rand.Text() + rand.Text()

func token(t *testing.T, audience auth.Audience, subject string, ttl time.Duration) string {
	t.Helper()
	tokens, err := auth.NewTokens(secret, audience, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := tokens.Issue(subject, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// broker plays the Order and the Delivery services.
type broker struct {
	t        *testing.T
	address  string
	producer *kgo.Client
}

func newBroker(t *testing.T, kafka *testenv.Kafka) *broker {
	t.Helper()
	kafka.CreateTopics(t, events.OrdersTopic, events.DeliveriesTopic)
	return &broker{t: t, address: kafka.Broker, producer: kafka.Client(t)}
}

// send insists, for the tests that restart Kafka.
func (b *broker) send(topic, orderID string, value []byte) {
	b.t.Helper()
	testenv.Eventually(b.t, patience, func() error {
		return b.producer.ProduceSync(b.t.Context(), &kgo.Record{Topic: topic, Key: []byte(orderID), Value: value}).FirstErr()
	})
}

func metadata(orderID, eventType string) *commonv1.EventMetadata {
	return &commonv1.EventMetadata{EventId: uuid.NewString(), OrderId: orderID, Type: eventType, Version: 1, OccurredAt: timestamppb.Now()}
}

func encode(t *testing.T, event proto.Message) []byte {
	t.Helper()
	value, err := proto.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// contractStatus of "" is UNSPECIFIED.
func contractStatus(name string) ordersv1.OrderStatus {
	return ordersv1.OrderStatus(ordersv1.OrderStatus_value["ORDER_STATUS_"+strings.ToUpper(name)])
}

// advance takes an order of alice from a status through others, one by one, and
// returns the messages. A new order comes from "".
func (b *broker) advance(orderID, previous string, statuses ...string) (sent [][]byte) {
	b.t.Helper()
	for _, current := range statuses {
		value := encode(b.t, &ordersv1.OrderEvent{
			Metadata: metadata(orderID, "order.status_changed"),
			Payload: &ordersv1.OrderEvent_OrderStatusChanged{OrderStatusChanged: &ordersv1.OrderStatusChanged{
				CustomerId: "alice", PreviousStatus: contractStatus(previous), CurrentStatus: contractStatus(current),
			}},
		})
		b.send(events.OrdersTopic, orderID, value)
		sent, previous = append(sent, value), current
	}
	return sent
}

func (b *broker) requestDelivery(orderID string) {
	b.t.Helper()
	b.send(events.OrdersTopic, orderID, encode(b.t, &ordersv1.OrderEvent{
		Metadata: metadata(orderID, "delivery.requested"),
		Payload: &ordersv1.OrderEvent_DeliveryRequested{DeliveryRequested: &ordersv1.DeliveryRequested{
			Pickup: &commonv1.GeoPoint{Latitude: 1, Longitude: 2}, Dropoff: &commonv1.GeoPoint{Latitude: 3, Longitude: 4},
		}},
	}))
}

func (b *broker) driverNearby(orderID string) {
	b.t.Helper()
	b.send(events.DeliveriesTopic, orderID, encode(b.t, &deliveriesv1.DeliveryEvent{
		Metadata: metadata(orderID, "delivery.driver_nearby"),
		Payload:  &deliveriesv1.DeliveryEvent_DeliveryDriverNearby{DeliveryDriverNearby: &deliveriesv1.DeliveryDriverNearby{DeliveryId: "d"}},
	}))
}

type instance struct {
	t       *testing.T
	url     string
	stop    context.CancelFunc
	stopped chan struct{}
	err     error // once stopped
}

// startInstance returns when the instance is ready. Its Redis is one that does
// not exist, which only the positions need.
func startInstance(t *testing.T, brokers string) *instance {
	t.Helper()
	return startInstanceWith(t, brokers, "redis://127.0.0.1:1")
}

func startInstanceWith(t *testing.T, brokers, redisURL string) *instance {
	t.Helper()
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()

	ctx, stop := context.WithCancel(t.Context())
	i := &instance{t: t, url: "http://" + address, stop: stop, stopped: make(chan struct{})}
	ready := make(chan struct{})
	go func() {
		defer close(i.stopped)
		i.err = serve(ctx, config{address: address, brokers: brokers, secret: secret, redis: redisURL}, func() { close(ready) })
	}()
	t.Cleanup(func() { stop(); <-i.stopped })
	select {
	case <-ready:
	case <-i.stopped:
		t.Fatal(i.err)
	case <-time.After(patience):
		t.Fatal("not ready")
	}
	return i
}

type answer struct {
	status int
	body   io.Reader
}

func (i *instance) get(orderID, token string) answer {
	i.t.Helper()
	return i.request(orderID, token, "")
}

func (i *instance) request(orderID, token, lastEventID string) answer {
	i.t.Helper()
	request, err := http.NewRequestWithContext(i.t.Context(), http.MethodGet, i.url+"/tracking/orders/"+orderID, nil)
	if err != nil {
		i.t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		i.t.Fatal(err)
	}
	i.t.Cleanup(func() { _ = response.Body.Close() })
	return answer{response.StatusCode, response.Body}
}

// client is alice following an order. Each event is "id data".
type client struct {
	t      *testing.T
	events chan string // closed with the connection
}

// follow waits for the instance to know the order.
func (i *instance) follow(orderID, token string) *client {
	i.t.Helper()
	return i.resume(orderID, token, "")
}

func (i *instance) resume(orderID, token, lastEventID string) *client {
	i.t.Helper()
	var response answer
	testenv.Eventually(i.t, patience, func() error {
		if response = i.request(orderID, token, lastEventID); response.status != http.StatusOK {
			return fmt.Errorf("got %d", response.status)
		}
		return nil
	})
	c := &client{t: i.t, events: make(chan string, 100)}
	go func() {
		defer close(c.events)
		var id string
		for lines := bufio.NewScanner(response.body); lines.Scan(); {
			if value, ok := strings.CutPrefix(lines.Text(), "id: "); ok {
				id = value
			}
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				c.events <- id + " " + data
			}
		}
	}()
	return c
}

// expect returns the data of the last event.
func (c *client) expect(ids ...string) (data string) {
	c.t.Helper()
	for _, want := range ids {
		select {
		case event, open := <-c.events:
			var id string
			if id, data, _ = strings.Cut(event, " "); !open || id != want {
				c.t.Fatalf("got %q (open = %v), want %s", event, open, want)
			}
		case <-time.After(patience):
			c.t.Fatalf("%s did not arrive", want)
		}
	}
	return data
}

func (c *client) expectEnd(within time.Duration) {
	c.t.Helper()
	select {
	case event, open := <-c.events:
		if open {
			c.t.Fatalf("got %q, want the end", event)
		}
	case <-time.After(within):
		c.t.Fatalf("still connected after %s", within)
	}
}

func TestEveryInstanceFollowsTheOrderToTheEnd(t *testing.T) {
	t.Parallel()
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID, alice := uuid.NewString(), token(t, auth.Customer, "alice", time.Hour)
	kafka.advance(orderID, "", "pending_payment")
	var clients []*client
	for range 2 {
		clients = append(clients, startInstance(t, kafka.address).follow(orderID, alice))
	}
	expect := func(ids ...string) (data string) {
		t.Helper()
		for _, client := range clients {
			data = client.expect(ids...)
		}
		return data
	}
	expect("pending_payment")
	kafka.advance(orderID, "pending_payment", "awaiting_restaurant", "preparing")
	kafka.requestDelivery(orderID)
	kafka.advance(orderID, "preparing", "driver_assigned")
	data := expect("awaiting_restaurant", "preparing", "driver_assigned")
	if want := `"pickup":{"latitude":1,"longitude":2},"dropoff":{"latitude":3,"longitude":4}`; !strings.Contains(data, want) {
		t.Errorf("got %s, want %s in it", data, want)
	}
	kafka.advance(orderID, "driver_assigned", "picked_up")
	kafka.driverNearby(orderID)
	expect("picked_up", "picked_up+nearby")
	kafka.advance(orderID, "picked_up", "delivered")
	expect("delivered")
	for _, client := range clients {
		client.expectEnd(patience)
	}
}

func TestRestartedInstanceIsReadyWithTheCurrentStatus(t *testing.T) {
	t.Parallel()
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID, alice := uuid.NewString(), token(t, auth.Customer, "alice", time.Hour)
	first := startInstance(t, kafka.address)
	kafka.advance(orderID, "", "pending_payment", "awaiting_restaurant", "preparing", "driver_assigned")
	kafka.driverNearby(orderID)
	before := first.follow(orderID, alice)
	first.stop()
	<-first.stopped
	for open := true; open; {
		_, open = <-before.events
	}
	kafka.advance(orderID, "driver_assigned", "picked_up") // while it is down

	second := startInstance(t, kafka.address)
	response := second.get(orderID, alice) // the first request, without trying again
	if response.status != http.StatusOK {
		t.Fatalf("got %d from an instance that is ready", response.status)
	}
	second.follow(orderID, alice).expect("picked_up", "picked_up+nearby")
}

func TestOldRepeatedAndInvalidMessages(t *testing.T) {
	t.Parallel()
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID, alice := uuid.NewString(), token(t, auth.Customer, "alice", time.Hour)
	history := kafka.advance(orderID, "", "pending_payment", "awaiting_restaurant", "preparing")
	alices := startInstance(t, kafka.address).follow(orderID, alice)
	alices.expect("preparing")

	skipped := func() float64 {
		return testenv.Metric(t, "larica_skipped_messages_total", map[string]string{"group": "realtime", "topic": events.OrdersTopic})
	}
	before := skipped()
	for _, message := range append(history, []byte("not protobuf")) {
		kafka.send(events.OrdersTopic, orderID, message)
	}
	kafka.advance(orderID, "preparing", "driver_assigned")
	alices.expect("driver_assigned") // and nothing else in between
	if skipped() == before {
		t.Error("the invalid message was not counted")
	}
}

func TestWhoCanFollow(t *testing.T) {
	t.Parallel()
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID := uuid.NewString()
	kafka.advance(orderID, "", "pending_payment")
	gateway := startInstance(t, kafka.address)
	valid := token(t, auth.Customer, "alice", time.Hour)

	bodies := map[string]bool{}
	for name, tt := range map[string]struct {
		orderID, token string
		status         int
	}{
		"owner":              {orderID, valid, http.StatusOK},
		"other customer":     {orderID, token(t, auth.Customer, "bob", time.Hour), http.StatusNotFound},
		"unknown order":      {uuid.NewString(), valid, http.StatusNotFound},
		"not an ID":          {"1", valid, http.StatusNotFound},
		"no token":           {orderID, "", http.StatusUnauthorized},
		"expired token":      {orderID, token(t, auth.Customer, "alice", -time.Second), http.StatusUnauthorized},
		"driver":             {orderID, token(t, auth.Driver, "alice", time.Hour), http.StatusUnauthorized},
		"no token, no order": {uuid.NewString(), "", http.StatusUnauthorized},
	} {
		response := gateway.get(tt.orderID, tt.token)
		if response.status != tt.status {
			t.Errorf("%s: got %d, want %d", name, response.status, tt.status)
		}
		if response.status == http.StatusNotFound {
			body, err := io.ReadAll(response.body)
			if err != nil {
				t.Fatal(err)
			}
			bodies[string(body)] = true
		}
	}
	if len(bodies) != 1 {
		t.Errorf("the answers tell which orders exist: %v", bodies)
	}
}

func TestConnectionEndsWithTheToken(t *testing.T) {
	t.Parallel()
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID := uuid.NewString()
	kafka.advance(orderID, "", "pending_payment")
	gateway := startInstance(t, kafka.address)
	short := token(t, auth.Customer, "alice", 3*time.Second)
	alice := gateway.follow(orderID, short)
	alice.expect("pending_payment")
	alice.expectEnd(patience)
	if response := gateway.get(orderID, short); response.status != http.StatusUnauthorized {
		t.Errorf("got %d after the token expired", response.status)
	}
}

func TestStopDoesNotWaitForTheClients(t *testing.T) {
	t.Parallel()
	const quick = 5 * time.Second // half of the time that the server gives to requests
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID := uuid.NewString()
	kafka.advance(orderID, "", "pending_payment")
	gateway := startInstance(t, kafka.address)
	alice := gateway.follow(orderID, token(t, auth.Customer, "alice", time.Hour))
	alice.expect("pending_payment")
	gateway.stop()
	alice.expectEnd(quick)
	select {
	case <-gateway.stopped:
	case <-time.After(quick):
		t.Fatal("the service is still stopping")
	}
}

func TestKafkaDownKeepsTheClients(t *testing.T) {
	t.Parallel()
	server, err := testenv.StartKafka(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Terminate(context.Background()) })
	kafka := newBroker(t, server)
	orderID, valid := uuid.NewString(), token(t, auth.Customer, "alice", time.Hour)
	kafka.advance(orderID, "", "pending_payment")
	gateway := startInstance(t, kafka.address)
	alice := gateway.follow(orderID, valid)
	alice.expect("pending_payment")

	if err := server.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	another := gateway.follow(orderID, valid)
	another.expect("pending_payment")
	if err := server.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	kafka.advance(orderID, "pending_payment", "awaiting_restaurant")
	alice.expect("awaiting_restaurant") // in the same connection
	another.expect("awaiting_restaurant")
}
