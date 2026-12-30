package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery/adapters/pg"
	"github.com/samuka7abr/larica/internal/delivery/adapters/positions"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// clock moves only when the test says so.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// assignment has a database of its own, but shares Redis, so its tests do not
// run in parallel.
type assignment struct {
	*fixture
	clock    *clock
	redis    *testenv.Redis
	index    *positions.Index
	assigner *app.Assigner
}

func newAssignment(t *testing.T, server *testenv.Redis) *assignment {
	t.Helper()
	f := &assignment{fixture: newFixture(t), clock: &clock{now: time.Now()}, redis: server}
	f.service = app.NewService(pg.NewStore(f.pool), timeouts, uuid.New, f.clock.Now)
	f.index = positions.NewIndex(server.Client(t))
	f.assigner = app.NewAssigner(f.service, f.index)
	return f
}

// instance has nothing in common with the others but the servers.
func (f *assignment) instance() *app.Assigner {
	pool := testenv.Pool(f.t, f.pool.Config().ConnString())
	service := app.NewService(pg.NewStore(pool), timeouts, uuid.New, f.clock.Now)
	return app.NewAssigner(service, positions.NewIndex(f.redis.Client(f.t)))
}

// ping puts a driver at that distance from every pickup.
func (f *assignment) ping(driver string, kilometers float64) {
	f.t.Helper()
	if err := f.put(driver, domain.Location{Latitude: 1 + kilometers/111.2, Longitude: 2}); err != nil {
		f.t.Fatal(err)
	}
}

// put forgets where the driver was, so that no rule about pings applies.
func (f *assignment) put(driver string, location domain.Location) error {
	if err := f.redis.Client(f.t).Del(f.t.Context(), "driver:"+driver).Err(); err != nil {
		return err
	}
	_, err := f.index.Store(f.t.Context(), app.Update{
		DriverID: driver, Position: domain.Position{Location: location, RecordedAt: f.clock.Now()}, Available: true,
	})
	return err
}

func (f *assignment) round() {
	f.t.Helper()
	if err := f.assigner.Round(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *assignment) assertDriver(d domain.Delivery, want string) {
	f.t.Helper()
	got := f.byOrder(d.OrderID)
	if got.Status != domain.StatusAssigned || got.DriverID != want {
		f.t.Fatalf("delivery is %s with driver %q, want %q", got.Status, got.DriverID, want)
	}
}

func outcome(t *testing.T, name string) float64 {
	return testenv.Metric(t, "larica_assignments_total", map[string]string{"outcome": name})
}

func TestTwoInstancesNeverShareADriver(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	var deliveries []domain.Delivery
	for range 20 {
		deliveries = append(deliveries, f.create())
	}
	instances := []*app.Assigner{f.instance(), f.instance()}
	for range 3 {
		// In the later rounds the index is wrong: all of them are busy.
		for i := range 10 {
			f.ping(fmt.Sprint("driver-", i), float64(i)/10)
		}
		for _, err := range together(len(instances), func(i int) error { return instances[i].Round(t.Context()) }) {
			if err != nil {
				t.Fatal(err)
			}
		}

		drivers := map[string]bool{}
		assigned := 0
		for _, d := range deliveries {
			d = f.byOrder(d.OrderID)
			if d.Status == domain.StatusSearching {
				f.assertTypes(d.OrderID)
				continue
			}
			assigned++
			drivers[d.DriverID] = true
			f.assertTypes(d.OrderID, "delivery.assigned")
		}
		if assigned != 10 || len(drivers) != 10 {
			t.Fatalf("%d deliveries assigned to %d drivers, want 10 to 10", assigned, len(drivers))
		}
		f.clock.advance(5 * time.Second)
	}
}

func TestNearestFreeDriverGetsTheDelivery(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	first, second := f.create(), f.create()
	f.assign(first, "ana")
	f.ping("ana", 1) // busy, but still in the index
	f.ping("caio", 3)
	f.ping("bia", 2)
	f.round()
	f.assertDriver(first, "ana")
	f.assertDriver(second, "bia")

	// Only who is free is still in the search.
	got, err := f.index.Nearest(t.Context(), second.Pickup, f.clock.Now())
	if err != nil || fmt.Sprint(got) != "[caio]" {
		t.Errorf("available drivers are %v, %v", got, err)
	}
}

// Until the next refresh of a tracker, the pings of a driver who has just been
// given a delivery put them back in the search, next to the restaurant.
func TestBusyDriversDoNotHideTheFreeOne(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	for i := range 45 { // more than two searches return
		busy := fmt.Sprintf("busy-%02d", i)
		f.assign(f.create(), busy)
		f.ping(busy, 1)
	}
	d := f.create()
	f.ping("ana", 3)
	f.round()
	f.assertDriver(d, "ana")
}

func TestDeliveryWaitsBetweenAttempts(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.create()
	f.round()
	f.ping("ana", 1)
	f.clock.advance(5*time.Second - time.Microsecond)
	f.round()
	f.assertStatus(d.OrderID, domain.StatusSearching)
	f.clock.advance(time.Microsecond)
	f.round()
	f.assertDriver(d, "ana")
}

func TestSearchWithoutDriversFailsOnce(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	failed := outcome(t, "no_driver")
	d := f.create()
	instances := []*app.Assigner{f.instance(), f.instance()}
	for elapsed := time.Duration(0); elapsed < timeouts.Search; elapsed += 5 * time.Second {
		f.round()
		f.assertStatus(d.OrderID, domain.StatusSearching)
		f.clock.advance(5 * time.Second)
	}
	f.clock.advance(time.Second) // the request is a little newer than the clock
	for range 2 {
		for _, err := range together(len(instances), func(i int) error { return instances[i].Round(t.Context()) }) {
			if err != nil {
				t.Fatal(err)
			}
		}
		f.clock.advance(5 * time.Second)
	}
	f.assertStatus(d.OrderID, domain.StatusFailed)
	f.assertTypes(d.OrderID, "delivery.failed")
	if got := outcome(t, "no_driver") - failed; got != 1 {
		t.Errorf("%v failures counted, want 1", got)
	}
}

// The service may have been down for the whole search.
func TestLateRequestStillGetsAnAttempt(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	lucky := f.create()
	f.clock.advance(time.Hour)
	f.ping("ana", 1)
	f.round()
	f.assertDriver(lucky, "ana")

	unlucky := f.create()
	f.round()
	f.assertStatus(unlucky.OrderID, domain.StatusFailed)
}

func TestErasedRedisDoesNotFreeADriver(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	first := f.create()
	f.ping("ana", 1)
	f.round()
	f.assertDriver(first, "ana")

	if err := f.redis.Client(t).FlushAll(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	second := f.create()
	f.round() // finds nobody
	f.ping("ana", 1)
	f.clock.advance(5 * time.Second)
	f.round() // finds who is busy
	f.assertDriver(first, "ana")
	f.assertStatus(second.OrderID, domain.StatusSearching)

	f.clock.advance(timeouts.Search)
	f.round()
	f.assertStatus(second.OrderID, domain.StatusFailed)
	f.assertDriver(first, "ana")
	f.assertTypes(first.OrderID, "delivery.assigned")
}

func TestSearchExpiresWithoutRedis(t *testing.T) {
	server, err := testenv.StartRedis(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Terminate(context.Background()) })
	f := newAssignment(t, server)
	first := f.create()
	f.ping("ana", 1)
	f.round()
	f.assertDriver(first, "ana")
	if err := server.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(previous)

	waiting := []domain.Delivery{f.create(), f.create(), f.create()}
	for range 5 {
		f.round()
		f.clock.advance(5 * time.Second)
	}
	for _, d := range waiting {
		f.assertStatus(d.OrderID, domain.StatusSearching)
	}
	if n := strings.Count(log.String(), "without Redis"); n != 1 {
		t.Errorf("the outage was logged %d times, want 1", n)
	}

	f.clock.advance(timeouts.Search)
	f.round()
	for _, d := range waiting {
		f.assertStatus(d.OrderID, domain.StatusFailed)
		f.assertTypes(d.OrderID, "delivery.failed")
	}
	f.assertDriver(first, "ana")

	// The search works again by itself.
	if err := server.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	last := f.create()
	testenv.Eventually(t, patience, func() error { return f.put("bia", last.Pickup) })
	f.round()
	f.assertDriver(last, "bia")
	if !strings.Contains(log.String(), "answering again") {
		t.Error("the recovery was not logged")
	}
}

// The rest of the round, like the late pickups, cannot wait for every search.
func TestSilentRedisDelaysARoundOnce(t *testing.T) {
	silent, err := new(net.ListenConfig).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	f := newAssignment(t, &testenv.Redis{Address: silent.Addr().String()})
	for range 10 {
		f.create()
	}
	started := time.Now()
	f.round()
	if elapsed := time.Since(started); elapsed > 5*time.Second { // of 10, if each one waited
		t.Errorf("the round took %s", elapsed)
	}
}

func TestLatePickupGoesToAnotherDriver(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	late := outcome(t, "late_pickup")
	durations := testenv.Metric(t, "larica_assignment_duration_seconds", nil)
	d, collected := f.create(), f.create()
	f.assign(d, "ana")
	f.assign(collected, "duda")
	if err := f.service.ConfirmPickup(t.Context(), "duda", collected.ID); err != nil {
		t.Fatal(err)
	}

	f.clock.advance(timeouts.Pickup - time.Microsecond)
	f.ping("bia", 2)
	f.round()
	f.assertDriver(d, "ana")

	f.clock.advance(time.Microsecond)
	f.ping("ana", 1) // nearer, and free as soon as the delivery is taken back
	f.round()
	f.assertDriver(d, "bia")
	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.assigned")
	f.assertStatus(collected.OrderID, domain.StatusPickedUp)
	f.assign(f.create(), "ana") // free for the others

	if got := outcome(t, "late_pickup") - late; got != 1 {
		t.Errorf("%v late pickups counted, want 1", got)
	}
	if got := testenv.Metric(t, "larica_assignment_duration_seconds", nil) - durations; got != 0 {
		t.Errorf("the wait for the pickup counted as time to assign")
	}
}

func TestOnlyDriverGetsTheDeliveryBack(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.create()
	f.ping("ana", 1)
	f.round()
	f.assertDriver(d, "ana")

	f.clock.advance(timeouts.Pickup)
	f.round()
	f.assertStatus(d.OrderID, domain.StatusSearching)
	f.clock.advance(time.Hour) // this search has no limit
	f.round()
	f.assertStatus(d.OrderID, domain.StatusSearching)

	f.clock.advance(5 * time.Second)
	f.ping("ana", 1)
	f.round()
	f.assertDriver(d, "ana")
	if err := f.service.ConfirmPickup(t.Context(), "ana", d.ID); err != nil {
		t.Errorf("a former driver who is the current one could not pick up: %v", err)
	}
	if err := f.service.ConfirmDelivery(t.Context(), "ana", d.ID); err != nil {
		t.Errorf("nor deliver: %v", err)
	}
	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.assigned", "delivery.picked_up", "delivery.completed")
}

func TestRunAssignsUntilStopped(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	assigned := outcome(t, "assigned")
	durations := testenv.Metric(t, "larica_assignment_duration_seconds", nil)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- f.assigner.Run(ctx, 10*time.Millisecond) }()

	f.ping("ana", 1)
	d := f.create()
	f.clock.advance(time.Second)
	testenv.Eventually(t, patience, func() error {
		if got := f.byOrder(d.OrderID).Status; got != domain.StatusAssigned {
			return fmt.Errorf("delivery is %s", got)
		}
		return nil
	})
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Errorf("stopped with %v", err)
	}
	if outcome(t, "assigned")-assigned != 1 || testenv.Metric(t, "larica_assignment_duration_seconds", nil)-durations != 1 {
		t.Error("the assignment was not counted once")
	}
}

// The searches of a round run side by side, over the same drivers.
func TestOneRoundGivesEveryDeliveryItsOwnDriver(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	const n = 20
	deliveries := make([]domain.Delivery, n)
	for i := range n {
		deliveries[i] = f.create()
		f.ping(fmt.Sprintf("driver-%02d", i), 1+float64(i)/100)
	}
	f.round()

	drivers := map[string]bool{}
	for _, d := range deliveries {
		got := f.byOrder(d.OrderID)
		if got.Status != domain.StatusAssigned || drivers[got.DriverID] {
			t.Fatalf("delivery is %s with driver %q, taken %t", got.Status, got.DriverID, drivers[got.DriverID])
		}
		drivers[got.DriverID] = true
	}
}
