package app_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery/adapters/pg"
	"github.com/samuka7abr/larica/internal/delivery/adapters/positions"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// tracker is one more instance. It only refreshes when the test says so.
func (f *assignment) tracker() *app.Tracker {
	f.t.Helper()
	pool := testenv.Pool(f.t, f.pool.Config().ConnString())
	service := app.NewService(pg.NewStore(pool), timeouts, uuid.New, f.clock.Now)
	tracker := app.NewTracker(service, positions.NewIndex(f.redis.Client(f.t)), domain.DefaultMaxSpeed)
	f.refresh(tracker)
	return tracker
}

func (f *assignment) refresh(trackers ...*app.Tracker) {
	f.t.Helper()
	for _, tracker := range trackers {
		if err := tracker.Refresh(f.t.Context()); err != nil {
			f.t.Fatal(err)
		}
	}
}

// at is a place some meters to the north of the dropoff of every order.
func at(meters float64) domain.Location {
	return domain.Location{Latitude: 3 + meters/111_195, Longitude: 4}
}

// send makes the time pass, so that the ping is always a new one.
func (f *assignment) send(connection *app.Connection, location domain.Location) {
	f.clock.advance(time.Second)
	connection.Ping(f.t.Context(), domain.Position{Location: location, RecordedAt: f.clock.Now()})
}

// lastPosition reads the driver from Redis.
func (f *assignment) lastPosition(driver string) string {
	f.t.Helper()
	latitude, err := f.redis.Client(f.t).HGet(f.t.Context(), "driver:"+driver, "latitude").Result()
	if err != nil && !errors.Is(err, goredis.Nil) {
		f.t.Fatal(err)
	}
	return latitude
}

func (f *assignment) assertPosition(driver string, want domain.Location) {
	f.t.Helper()
	if got := f.lastPosition(driver); got != fmt.Sprint(want.Latitude) {
		f.t.Fatalf("%s is at %q, want %v", driver, got, want.Latitude)
	}
}

// watch returns the positions that the customer of an order could see since the
// last call.
func (f *assignment) watch(orderID uuid.UUID) func() []*deliveryv1.OrderLocation {
	f.t.Helper()
	client, name := f.redis.Client(f.t), "location:"+orderID.String()
	channel := client.Subscribe(f.t.Context(), name)
	f.t.Cleanup(func() { _ = channel.Close() })
	if _, err := channel.Receive(f.t.Context()); err != nil { // subscribed
		f.t.Fatal(err)
	}
	return func() (seen []*deliveryv1.OrderLocation) {
		f.t.Helper()
		if err := client.Publish(f.t.Context(), name, "end").Err(); err != nil {
			f.t.Fatal(err)
		}
		for {
			message, err := channel.ReceiveMessage(f.t.Context())
			if err != nil {
				f.t.Fatal(err)
			}
			if message.Payload == "end" {
				return seen
			}
			location := &deliveryv1.OrderLocation{}
			if err := proto.Unmarshal([]byte(message.Payload), location); err != nil {
				f.t.Fatal(err)
			}
			seen = append(seen, location)
		}
	}
}

func pings(t *testing.T, result string) float64 {
	return testenv.Metric(t, "larica_pings_total", map[string]string{"result": result})
}

// logs can be read while others write.
type logs struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *logs) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func captureLog(t *testing.T) *logs {
	log, previous := &logs{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return log
}

func TestBadPingsAreCountedAndIgnored(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	log := captureLog(t)
	ana := f.tracker().Connect("ana")
	f.send(ana, at(0))
	now := f.clock.Now()
	for name, test := range map[string]struct {
		ping domain.Position
		want string
	}{
		"out of order": {domain.Position{Location: at(1), RecordedAt: now.Add(-time.Millisecond)}, "out_of_order"},
		"repeated":     {domain.Position{Location: at(1), RecordedAt: now}, "out_of_order"},
		"future":       {domain.Position{Location: at(1), RecordedAt: now.Add(time.Minute)}, "future"},
		"stale":        {domain.Position{Location: at(1), RecordedAt: now.Add(-time.Minute)}, "stale"},
		"no time":      {domain.Position{Location: at(1)}, "invalid"},
		"not a number": {domain.Position{Location: domain.Location{Latitude: math.NaN()}, RecordedAt: now.Add(time.Second)}, "invalid"},
		"off the map":  {domain.Position{Location: domain.Location{Longitude: 181}, RecordedAt: now.Add(time.Second)}, "invalid"},
		"at the pole":  {domain.Position{Location: domain.Location{Latitude: 85.06}, RecordedAt: now.Add(time.Second)}, "invalid"},
		"impossible":   {domain.Position{Location: at(5_000), RecordedAt: now.Add(time.Second)}, "too_fast"},
	} {
		before := pings(t, test.want)
		ana.Ping(t.Context(), test.ping)
		if got := pings(t, test.want) - before; got != 1 {
			t.Errorf("%s: counted %v as %s", name, got, test.want)
		}
		f.assertPosition("ana", at(0))
	}
	accepted := pings(t, "accepted")
	f.send(ana, at(10)) // after all those
	f.assertPosition("ana", at(10))
	if got := pings(t, "accepted") - accepted; got != 1 {
		t.Errorf("counted %v as accepted", got)
	}
	if log.String() != "" {
		t.Errorf("logged %s", log)
	}
}

func TestWrongPositionIsForgotten(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	tracker := f.tracker()
	ana := tracker.Connect("ana")
	f.send(ana, at(50_000)) // the first fix of the GPS is wrong
	for range 19 {
		f.send(ana, at(0))
		f.assertPosition("ana", at(50_000))
	}
	f.send(ana, at(0))
	f.assertPosition("ana", at(0))

	// A new connection does not make a jump possible.
	again := tracker.Connect("ana")
	f.send(again, at(50_000))
	f.assertPosition("ana", at(0))
	f.send(again, at(20))
	f.assertPosition("ana", at(20))
}

func TestPositionNeverGoesBackInTime(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.create()
	f.assign(d, "ana")
	if err := f.service.ConfirmPickup(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	instances := []*app.Tracker{f.tracker(), f.tracker()}
	seen := f.watch(d.OrderID)
	start := f.clock.Now()
	f.clock.advance(time.Second)
	const each = 200
	together(len(instances), func(i int) error {
		connection := instances[i].Connect("ana")
		for n := range each {
			recordedAt := start.Add(time.Duration(2*n+i+1) * time.Millisecond)
			connection.Ping(t.Context(), domain.Position{Location: at(1_000 + float64(n)), RecordedAt: recordedAt})
		}
		return nil
	})
	var last time.Time
	locations := seen()
	for _, location := range locations {
		if at := location.GetRecordedAt().AsTime(); !at.After(last) {
			t.Fatalf("%s was published after %s", at, last)
		} else {
			last = at
		}
	}
	if want := start.Add(2 * each * time.Millisecond).Truncate(time.Millisecond); !last.Equal(want) || len(locations) < each {
		t.Errorf("%d positions until %s, want at least %d until %s", len(locations), last, each, want)
	}
}

func TestCustomerSeesTheDriverOnlyWhileTheyHaveTheOrder(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.create()
	seen := f.watch(d.OrderID)
	assertSeen := func(when string, want int) {
		t.Helper()
		if got := seen(); len(got) != want {
			t.Errorf("%s: the customer saw %v, want %d positions", when, got, want)
		}
	}
	tracker := f.tracker()
	ana := tracker.Connect("ana")
	f.send(ana, at(1_000))
	f.assign(d, "ana")
	f.send(ana, at(1_000))
	f.refresh(tracker)
	f.send(ana, at(1_000))
	if err := f.service.ConfirmPickup(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	f.send(ana, at(1_000))
	assertSeen("before the pickup is known", 0)
	if n := f.redis.Client(t).Exists(t.Context(), "location:"+d.OrderID.String()).Val(); n != 0 {
		t.Error("there is a position in Redis before the pickup")
	}

	f.refresh(tracker)
	f.send(ana, at(1_010))
	f.send(ana, at(1_020))
	assertSeen("with the order", 2)

	if err := f.service.ConfirmDelivery(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	seen() // this instance only finds out when it refreshes
	f.refresh(tracker)
	f.send(ana, at(1_030))
	assertSeen("after the delivery is known", 0)
	f.assertPosition("ana", at(1_030))
}

func TestOrdersAreLeftAloneWhileTheDatabaseDoesNotAnswer(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.create()
	f.assign(d, "ana")
	if err := f.service.ConfirmPickup(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	seen := f.watch(d.OrderID)
	tracker := f.tracker()
	ana, bia := tracker.Connect("ana"), tracker.Connect("bia")
	for second := range 6 { // without a refresh; bia sends right after ana
		f.send(ana, at(1_000))
		bia.Ping(t.Context(), domain.Position{Location: at(2_000), RecordedAt: f.clock.Now()})
		want := 1
		if second >= 3 {
			want = 0
		}
		if got := seen(); len(got) != want {
			t.Errorf("after %d s the customer saw %v, want %d positions", second+1, got, want)
		}
		if second == 2 { // bia was free, but who knows now
			if err := f.index.Remove(t.Context(), "bia"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if drivers, err := f.index.Nearest(t.Context(), at(0), f.clock.Now()); err != nil || len(drivers) != 0 {
		t.Errorf("available drivers are %v, %v", drivers, err)
	}
	f.assertPosition("bia", at(2_000))

	f.refresh(tracker)
	f.send(ana, at(1_000))
	if len(seen()) != 1 {
		t.Error("the customer does not see the driver again")
	}
}

func TestFreeDriverIsFoundByTheirPings(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	tracker := f.tracker()
	ana := tracker.Connect("ana")
	pickup := domain.Location{Latitude: 1, Longitude: 2}
	first := f.create()
	f.send(ana, pickup)
	f.round()
	f.assertDriver(first, "ana")

	f.refresh(tracker)
	f.send(ana, pickup)
	available := func() string {
		drivers, err := f.index.Nearest(t.Context(), pickup, f.clock.Now())
		return fmt.Sprint(drivers, err)
	}
	if got := available(); got != "[] <nil>" {
		t.Errorf("available with a delivery: %s", got)
	}
	if err := f.cancel(first.OrderID); err != nil {
		t.Fatal(err)
	}
	f.refresh(tracker)
	f.send(ana, pickup)
	if got := available(); got != "[ana] <nil>" {
		t.Errorf("available after the cancellation: %s", got)
	}
}

func TestPingsSurviveAnOutageOfRedis(t *testing.T) {
	server, err := testenv.StartRedis(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Terminate(context.Background()) })
	f := newAssignment(t, server)
	tracker := f.tracker()
	log := captureLog(t)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- tracker.Run(ctx, 10*time.Millisecond) }()

	if err := server.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	lost := pings(t, "not_stored")
	const drivers, each = 100, 3
	began := time.Now()
	together(drivers, func(i int) error {
		connection := tracker.Connect(fmt.Sprint("driver-", i))
		for n := range each {
			connection.Ping(ctx, domain.Position{Location: at(0), RecordedAt: f.clock.Now().Add(time.Duration(n) * time.Millisecond)})
		}
		return nil
	})
	if elapsed := time.Since(began); elapsed > 10*time.Second {
		t.Errorf("the pings took %s", elapsed)
	}
	if got := pings(t, "not_stored") - lost; got != drivers*each {
		t.Errorf("%v pings counted as not stored, want %d", got, drivers*each)
	}

	if err := server.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ana := tracker.Connect("ana")
	testenv.Eventually(t, patience, func() error {
		f.send(ana, at(0))
		if !strings.Contains(log.String(), "stored again") {
			return errors.New("the recovery was not logged")
		}
		return nil
	})
	f.assertPosition("ana", at(0))
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Errorf("stopped with %v", err)
	}
	// One from this service when it stops and one when it is back. The library
	// may have its own.
	if n := strings.Count(log.String(), "\n"); n > 5 || strings.Count(log.String(), "lost without Redis") != 1 {
		t.Errorf("%d lines of log:\n%s", n, log)
	}
}
