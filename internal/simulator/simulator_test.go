package simulator_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/simulator"
	"github.com/samuka7abr/larica/internal/simulator/routes"
)

const timeout = 20 * time.Second

// The customer and the restaurant are about 1.5 km apart, by streets that turn
// at a corner.
var (
	home       = routes.Point{Latitude: -23.56, Longitude: -46.66}
	corner     = routes.Point{Latitude: -23.56, Longitude: -46.65}
	restaurant = routes.Point{Latitude: -23.55, Longitude: -46.65}
	file       = routes.File{
		Customers: []routes.Place{{ID: "c", Point: home}},
		Routes: []routes.Route{
			{From: "c", To: "r", Points: []routes.Point{home, corner, restaurant}},
			{From: "r", To: "c", Points: []routes.Point{restaurant, corner, home}},
		},
	}
)

type event struct {
	call string // "ping", "pickup" or "delivery"
	at   routes.Point
	when time.Time
}

type driver struct {
	assignment *deliveryv1.Assignment
	changed    chan struct{}
	cut        chan struct{}
	streams    int
	events     []event
}

// fake follows the contract of DriverService. The driver is the subject of the
// token, and the assignment is sent on connection and after each change.
type fake struct {
	deliveryv1.UnimplementedDriverServiceServer
	// answer decides the result of a confirmation. A nil error applies it.
	answer func(call, deliveryID string) (apply bool, err error)

	mu      sync.Mutex
	drivers map[string]*driver
	peers   map[string]bool
}

// driverLocked must be called with the lock held.
func (f *fake) driverLocked(id string) *driver {
	d := f.drivers[id]
	if d == nil {
		d = &driver{changed: make(chan struct{}, 1), cut: make(chan struct{}, 1)}
		f.drivers[id] = d
	}
	return d
}

func (f *fake) Track(stream grpc.BidiStreamingServer[deliveryv1.TrackRequest, deliveryv1.TrackResponse]) error {
	ctx := stream.Context()
	f.mu.Lock()
	d := f.driverLocked(rpc.Subject(ctx))
	d.streams++
	if from, ok := peer.FromContext(ctx); ok {
		f.peers[from.Addr.String()] = true
	}
	f.mu.Unlock()

	received := make(chan struct{})
	go func() {
		for {
			request, err := stream.Recv()
			if err != nil {
				close(received)
				return
			}
			location := request.GetLocation()
			f.mu.Lock()
			d.events = append(d.events, event{
				call: "ping", when: request.GetRecordedAt().AsTime(),
				at: routes.Point{Latitude: location.GetLatitude(), Longitude: location.GetLongitude()},
			})
			f.mu.Unlock()
		}
	}()
	for {
		f.mu.Lock()
		response := &deliveryv1.TrackResponse{Assignment: d.assignment}
		f.mu.Unlock()
		if err := stream.Send(response); err != nil {
			return err
		}
		select {
		case <-d.changed:
		case <-d.cut:
			return status.Error(codes.Unavailable, "cut")
		case <-received:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (f *fake) ConfirmPickup(ctx context.Context, request *deliveryv1.ConfirmPickupRequest) (*deliveryv1.ConfirmPickupResponse, error) {
	return &deliveryv1.ConfirmPickupResponse{}, f.confirm(rpc.Subject(ctx), "pickup", request.GetDeliveryId())
}

func (f *fake) ConfirmDelivery(ctx context.Context, request *deliveryv1.ConfirmDeliveryRequest) (*deliveryv1.ConfirmDeliveryResponse, error) {
	return &deliveryv1.ConfirmDeliveryResponse{}, f.confirm(rpc.Subject(ctx), "delivery", request.GetDeliveryId())
}

func (f *fake) confirm(driverID, call, deliveryID string) error {
	apply, err := true, error(nil)
	if f.answer != nil {
		apply, err = f.answer(call, deliveryID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.driverLocked(driverID)
	d.events = append(d.events, event{call: call})
	if apply && d.assignment.GetDeliveryId() == deliveryID {
		var next *deliveryv1.Assignment
		if call == "pickup" {
			next = assignment(deliveryID, true)
		}
		d.setLocked(next)
	}
	return err
}

func (d *driver) setLocked(a *deliveryv1.Assignment) {
	d.assignment = a
	signal(d.changed)
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (f *fake) assign(driverID string, a *deliveryv1.Assignment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.driverLocked(driverID).setLocked(a)
}

func (f *fake) state(driverID string) (events []event, streams int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.driverLocked(driverID)
	return slices.Clone(d.events), d.streams
}

func (f *fake) cut(driverID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	signal(f.driverLocked(driverID).cut)
}

func assignment(id string, pickedUp bool) *deliveryv1.Assignment {
	point := func(p routes.Point) *commonv1.GeoPoint {
		return &commonv1.GeoPoint{Latitude: p.Latitude, Longitude: p.Longitude}
	}
	return &deliveryv1.Assignment{
		DeliveryId: id, OrderId: "order-" + id,
		Pickup: point(restaurant), Dropoff: point(home), PickedUp: pickedUp,
	}
}

// clock is the real one, moved ahead by the test.
type clock struct{ ahead atomic.Int64 }

func (c *clock) now() time.Time          { return time.Now().Add(time.Duration(c.ahead.Load())) }
func (c *clock) advance(d time.Duration) { c.ahead.Add(int64(d)) }

const firstDriver = "sim-driver-0001"

// start runs the simulator against the fake until the end of the test.
func start(t *testing.T, server *fake, config simulator.Config) {
	t.Helper()
	server.drivers, server.peers = map[string]*driver{}, map[string]bool{}
	if config.Now == nil {
		config.Now = time.Now
	}
	secret := rand.Text() + rand.Text()
	tokens, err := auth.NewTokens(secret, auth.Driver, config.Now)
	if err != nil {
		t.Fatal(err)
	}
	config.Tokens, config.Routes, config.Address = tokens, file, testenv.FreeAddress(t)

	ctx, cancel := context.WithCancel(t.Context())
	var running sync.WaitGroup
	listening := make(chan struct{})
	running.Go(func() {
		register := func(r grpc.ServiceRegistrar) { deliveryv1.RegisterDriverServiceServer(r, server) }
		// As behind a proxy, a connection carries only so many streams.
		if err := rpc.Serve(ctx, config.Address, tokens, register, func() { close(listening) }, grpc.MaxConcurrentStreams(100)); err != nil {
			t.Log(err)
		}
	})
	<-listening
	running.Go(func() {
		if err := simulator.Run(ctx, config, func() {}); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() { cancel(); running.Wait() })
}

// wait returns the events of the first driver once they satisfy the condition.
func wait(t *testing.T, server *fake, what string, condition func([]event, int) bool) []event {
	t.Helper()
	var events []event
	testenv.Eventually(t, timeout, func() error {
		var streams int
		events, streams = server.state(firstDriver)
		if !condition(events, streams) {
			return fmt.Errorf("waiting for %s", what)
		}
		return nil
	})
	return events
}

func count(events []event, call string) (n int) {
	for _, e := range events {
		if e.call == call {
			n++
		}
	}
	return n
}

func index(events []event, call string) int {
	return slices.IndexFunc(events, func(e event) bool { return e.call == call })
}

func near(events []event, p routes.Point, meters float64) bool {
	return slices.ContainsFunc(events, func(e event) bool { return e.call == "ping" && routes.Distance(e.at, p) < meters })
}

// standsAt tells if the last pings were all sent from the point.
func standsAt(events []event, p routes.Point) bool {
	return len(events) >= 3 && !slices.ContainsFunc(events[len(events)-3:], func(e event) bool {
		return e.call != "ping" || routes.Distance(e.at, p) > 1
	})
}

func TestDriverDeliversAlongTheRoute(t *testing.T) {
	server := &fake{}
	start(t, server, simulator.Config{Drivers: 1, Speedup: 300, Interval: 10 * time.Millisecond})
	wait(t, server, "an idle driver", func(e []event, _ int) bool { return standsAt(e, home) })

	server.assign(firstDriver, assignment("d1", false))
	events := wait(t, server, "the delivery", func(e []event, _ int) bool {
		return count(e, "delivery") == 1 && standsAt(e, home)
	})

	pickup, delivery := index(events, "pickup"), index(events, "delivery")
	if count(events, "pickup") != 1 || pickup < 0 || pickup > delivery {
		t.Fatalf("pickup at %d, delivery at %d, %d pickups", pickup, delivery, count(events, "pickup"))
	}
	for name, leg := range map[string]struct {
		events []event
		end    routes.Point
	}{"to the restaurant": {events[:pickup], restaurant}, "to the customer": {events[pickup:delivery], home}} {
		if !near(leg.events, corner, 300) {
			t.Errorf("%s: the driver did not follow the route", name)
		}
		// Delivery hears the arrival before the confirmation.
		if last := leg.events[len(leg.events)-1]; routes.Distance(last.at, leg.end) > 1 {
			t.Errorf("%s: confirmed at %v, want %v", name, last.at, leg.end)
		}
	}
}

func TestAfterTheStreamIsCutTheDriverIsWhereTheClockSays(t *testing.T) {
	server, clock := &fake{}, &clock{}
	start(t, server, simulator.Config{Drivers: 1, Speedup: 1, Interval: 10 * time.Millisecond, Now: clock.now})
	server.assign(firstDriver, assignment("d1", false))
	wait(t, server, "the start", func(e []event, _ int) bool { return near(e, home, 20) && count(e, "ping") > 2 })

	// 2 minutes at 30 km/h are 1 km, which ends on the first street.
	clock.advance(2 * time.Minute)
	server.cut(firstDriver)
	events := wait(t, server, "a new stream", func(e []event, streams int) bool {
		return streams == 2 && near(e[len(e)-1:], routes.Along(file.Routes[0].Points, 1000), 100)
	})
	if count(events, "pickup") != 0 {
		t.Fatal("picked up before arriving")
	}

	// The first token is no longer valid, so this stream needs a new one.
	clock.advance(2 * time.Hour)
	server.cut(firstDriver)
	wait(t, server, "the pickup", func(e []event, streams int) bool { return streams == 3 && count(e, "pickup") == 1 })
}

func TestDeliveryAlreadyPickedUpGoesStraightToTheCustomer(t *testing.T) {
	server := &fake{}
	// As after a restart of the simulator: the fake already has it on connection.
	start(t, server, simulator.Config{Drivers: 1, Speedup: 1000, Interval: 10 * time.Millisecond})
	server.assign(firstDriver, assignment("d1", true))
	events := wait(t, server, "the delivery", func(e []event, _ int) bool { return count(e, "delivery") == 1 })
	if count(events, "pickup") != 0 {
		t.Fatal("confirmed a pickup again")
	}
}

func TestLostAnswerIsRepeated(t *testing.T) {
	var lost atomic.Bool
	server := &fake{answer: func(string, string) (bool, error) {
		if lost.CompareAndSwap(false, true) {
			return false, status.Error(codes.Unavailable, "the answer is lost")
		}
		return true, nil
	}}
	start(t, server, simulator.Config{Drivers: 1, Speedup: 1000, Interval: 10 * time.Millisecond})
	server.assign(firstDriver, assignment("d1", false))
	events := wait(t, server, "the delivery", func(e []event, _ int) bool { return count(e, "delivery") == 1 })
	if got := count(events, "pickup"); got != 2 {
		t.Fatalf("%d pickups", got)
	}
}

func TestRefusedDeliveryIsDropped(t *testing.T) {
	for name, code := range map[string]codes.Code{"cancelled or given to another": codes.FailedPrecondition, "unknown": codes.NotFound} {
		t.Run(name, func(t *testing.T) {
			server := &fake{answer: func(_, id string) (bool, error) {
				if id == "d1" {
					return false, status.Error(code, "no")
				}
				return true, nil
			}}
			start(t, server, simulator.Config{Drivers: 1, Speedup: 1000, Interval: 10 * time.Millisecond})
			server.assign(firstDriver, assignment("d1", false))
			// Delivery still says d1 for a while: the driver stays at the restaurant.
			events := wait(t, server, "the refusal", func(e []event, _ int) bool {
				return count(e, "pickup") == 1 && standsAt(e, restaurant)
			})
			server.assign(firstDriver, assignment("d1", false))
			wait(t, server, "more pings", func(e []event, _ int) bool { return len(e) > len(events)+5 })

			server.assign(firstDriver, assignment("d2", false))
			events = wait(t, server, "the next delivery", func(e []event, _ int) bool { return count(e, "delivery") == 1 })
			if got := count(events, "pickup"); got != 2 {
				t.Fatalf("%d pickups", got)
			}
		})
	}
}

func TestEmptyAssignmentStopsTheDriver(t *testing.T) {
	server, clock := &fake{}, &clock{}
	start(t, server, simulator.Config{Drivers: 1, Speedup: 1, Interval: 10 * time.Millisecond, Now: clock.now})
	server.assign(firstDriver, assignment("d1", false))
	wait(t, server, "the start", func(e []event, _ int) bool { return count(e, "ping") > 2 })
	clock.advance(time.Minute)
	halfway := routes.Along(file.Routes[0].Points, 500)
	wait(t, server, "the way", func(e []event, _ int) bool { return near(e, halfway, 50) })

	server.assign(firstDriver, nil)
	wait(t, server, "the stop", func(e []event, _ int) bool {
		n := len(e)
		return n > 3 && e[n-1].at == e[n-3].at && routes.Distance(e[n-1].at, halfway) < 100
	})
}

func TestOneThousandDriversShareSeveralConnections(t *testing.T) {
	server := &fake{}
	const drivers = 1000
	start(t, server, simulator.Config{Drivers: drivers, Speedup: 1, Interval: time.Second, Seed: 7})
	var first []time.Time
	testenv.Eventually(t, timeout, func() error {
		server.mu.Lock()
		defer server.mu.Unlock()
		first = first[:0]
		for _, d := range server.drivers {
			if len(d.events) >= 2 {
				first = append(first, d.events[0].when)
			}
		}
		if len(first) != drivers {
			return fmt.Errorf("%d drivers pinged twice", len(first))
		}
		return nil
	})
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.peers) < drivers/100 {
		t.Errorf("%d connections", len(server.peers))
	}
	// They do not all send at once.
	if spread := slices.MaxFunc(first, time.Time.Compare).Sub(slices.MinFunc(first, time.Time.Compare)); spread < 500*time.Millisecond {
		t.Errorf("the first pings came within %s", spread)
	}
}

// The server of these tests takes 100 calls at a time per connection, and every
// open stream is one of them.
func TestFullConnectionStillConfirms(t *testing.T) {
	server := &fake{}
	start(t, server, simulator.Config{Drivers: 100, Speedup: 1000, Interval: 50 * time.Millisecond})
	testenv.Eventually(t, timeout, func() error {
		server.mu.Lock()
		defer server.mu.Unlock()
		if len(server.drivers) != 100 {
			return fmt.Errorf("%d drivers connected", len(server.drivers))
		}
		return nil
	})
	server.assign(firstDriver, assignment("d1", false))
	wait(t, server, "the delivery", func(e []event, _ int) bool { return count(e, "delivery") == 1 })
}

func TestWithoutDriversItOnlyWaits(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ready := false
	// Nothing listens at the address, and nothing is needed to sign.
	config := simulator.Config{Speedup: 1, Interval: time.Second, Now: time.Now}
	if err := simulator.Run(ctx, config, func() { ready = true; cancel() }); err != nil || !ready {
		t.Fatalf("got %v, ready = %v", err, ready)
	}
}

func TestInvalidConfigIsRefused(t *testing.T) {
	for name, config := range map[string]simulator.Config{
		"negative drivers": {Drivers: -1, Speedup: 1, Interval: time.Second},
		"no speed":         {Drivers: 1, Interval: time.Second},
		"no interval":      {Drivers: 1, Speedup: 1},
	} {
		if err := simulator.Run(t.Context(), config, func() { t.Error("ready") }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
