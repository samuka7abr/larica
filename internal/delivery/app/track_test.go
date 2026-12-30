package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery/adapters/grpcapi"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// track is the stream of a driver.
type track struct {
	t      *testing.T
	stream grpc.BidiStreamingClient[deliveryv1.TrackRequest, deliveryv1.TrackResponse]
}

func (d driver) track() track {
	d.t.Helper()
	stream, err := d.client.Track(d.context())
	if err != nil {
		d.t.Fatal(err)
	}
	return track{d.t, stream}
}

func (s track) next() *deliveryv1.Assignment {
	s.t.Helper()
	response, err := s.stream.Recv()
	if err != nil {
		s.t.Fatal(err)
	}
	return response.GetAssignment()
}

func (s track) send(location domain.Location, recordedAt time.Time) {
	s.t.Helper()
	err := s.stream.Send(&deliveryv1.TrackRequest{
		Location:   &commonv1.GeoPoint{Latitude: location.Latitude, Longitude: location.Longitude},
		RecordedAt: timestamppb.New(recordedAt),
	})
	if err != nil {
		s.t.Fatal(err)
	}
}

// waitPings waits until that many pings, of any kind, are handled.
func waitPings(t *testing.T, want float64) {
	t.Helper()
	testenv.Eventually(t, patience, func() error {
		if got := testenv.Metric(t, "larica_pings_total", nil); got != want {
			return fmt.Errorf("%v pings, want %v", got, want)
		}
		return nil
	})
}

// carrying returns a delivery that is with the driver.
func (f *assignment) carrying(driver string) domain.Delivery {
	f.t.Helper()
	d := f.create()
	f.assign(d, driver)
	if err := f.service.ConfirmPickup(f.t.Context(), driver, d.ID); err != nil {
		f.t.Fatal(err)
	}
	return d
}

func TestDriverIsToldOfEachChange(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	tracker := f.tracker()
	stream := serve(t, f.service, tracker).called("ana").track()
	if got := stream.next(); got != nil {
		t.Fatalf("got %v on connection", got)
	}
	d := f.create()
	f.assign(d, "ana")
	f.refresh(tracker, tracker) // the second one changes nothing
	got := stream.next()
	if got.GetDeliveryId() != d.ID.String() || got.GetOrderId() != d.OrderID.String() || got.GetPickedUp() ||
		got.GetPickup().GetLatitude() != 1 || got.GetDropoff().GetLongitude() != 4 || got.GetDropoffAddress() != d.Dropoff.Text {
		t.Fatalf("got %v", got)
	}
	if err := f.service.ConfirmPickup(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	f.refresh(tracker)
	if got := stream.next(); got.GetDeliveryId() != d.ID.String() || !got.GetPickedUp() {
		t.Fatalf("got %v after the pickup", got)
	}
	if err := f.service.ConfirmDelivery(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	f.refresh(tracker)
	if got := stream.next(); got != nil {
		t.Fatalf("got %v after the delivery", got)
	}
}

// Nothing to deliver and not knowing are different things.
func TestDriverWaitsUntilTheirDeliveryIsKnown(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.carrying("ana")
	tracker := app.NewTracker(f.service, f.index, domain.DefaultMaxSpeed)
	stream := serve(t, f.service, tracker).called("ana").track()
	before := testenv.Metric(t, "larica_pings_total", nil)
	stream.send(at(1_000), f.clock.Now())
	waitPings(t, before+1) // the stream is open
	f.refresh(tracker)
	if got := stream.next(); got.GetDeliveryId() != d.ID.String() {
		t.Fatalf("got %v", got)
	}
}

func TestTwoInstancesTellOfOneArrival(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(trace.NewTracerProvider(trace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	f := newAssignment(t, testenv.SharedRedis(t))
	log := captureLog(t)
	trackers := []*app.Tracker{f.tracker(), f.tracker()}
	var streams []track
	for _, tracker := range trackers {
		stream := serve(t, f.service, tracker).called("ana").track()
		stream.next()
		streams = append(streams, stream)
	}
	everywhere := func(location domain.Location) {
		t.Helper()
		before := testenv.Metric(t, "larica_pings_total", nil)
		f.clock.advance(time.Second)
		for i, stream := range streams {
			stream.send(location, f.clock.Now().Add(time.Duration(i)*time.Millisecond))
		}
		waitPings(t, before+float64(len(streams)))
	}

	d := f.create()
	f.assign(d, "ana")
	f.refresh(trackers...)
	everywhere(at(150)) // the customer lives near the restaurant
	f.assertTypes(d.OrderID, "delivery.assigned")
	if err := f.service.ConfirmPickup(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	f.refresh(trackers...)
	everywhere(at(201))
	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.picked_up")

	// Both know that there was no notice yet, and wait for the same lock.
	holder, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(t.Context(), "SELECT FROM deliveries FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	before := testenv.Metric(t, "larica_pings_total", nil)
	f.clock.advance(time.Second)
	for _, stream := range streams {
		stream.send(at(199), f.clock.Now()) // the same ping, by two ways
	}
	waitPings(t, before+2)
	f.waitBlocked(2)
	if err := holder.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	everywhere(at(100))
	f.refresh(trackers...)
	everywhere(at(50))
	want := []string{"delivery.assigned", "delivery.picked_up", "delivery.driver_nearby"}
	f.assertTypes(d.OrderID, want...)
	if err := f.service.ConfirmDelivery(t.Context(), "ana", d.ID); err != nil {
		t.Fatal(err)
	}
	everywhere(at(0)) // before the refresh
	f.assertTypes(d.OrderID, append(want, "delivery.completed")...)

	if got := f.published(d.OrderID)[2].GetMetadata().GetTraceparent(); got != parent {
		t.Errorf("the arrival has traceparent %q", got)
	}
	for _, span := range recorder.Started() {
		if span.SpanKind() == oteltrace.SpanKindServer {
			t.Errorf("the pings are in the span %s", span.Name())
		}
	}
	if !strings.Contains(log.String(), "driver arrived") {
		t.Errorf("logged %s", log)
	}
	for _, meters := range []float64{150, 201, 199, 100, 50} {
		if strings.Contains(log.String(), fmt.Sprint(at(meters).Latitude)) {
			t.Errorf("a position was logged: %s", log)
		}
	}
}

func TestArrivalDoesNotNeedRedis(t *testing.T) {
	f := newAssignment(t, &testenv.Redis{Address: testenv.FreeAddress(t)}) // nobody listens
	d := f.carrying("ana")
	ana := f.tracker().Connect("ana")
	defer ana.Close()
	for range 2 {
		f.send(ana, at(10))
	}
	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.picked_up", "delivery.driver_nearby")
}

func TestOldConnectionsAreReplaced(t *testing.T) {
	if grpcapi.MaxConnectionAge != 5*time.Minute {
		t.Errorf("connections last %s", grpcapi.MaxConnectionAge)
	}
	f := newAssignment(t, testenv.SharedRedis(t))
	d := f.carrying("ana")
	tracker := f.tracker()
	ana := serve(t, f.service, tracker, grpcapi.KeepAlive(500*time.Millisecond)).called("ana")
	for attempt := range 2 {
		stream := ana.track()
		if got := stream.next(); got.GetDeliveryId() != d.ID.String() || !got.GetPickedUp() {
			t.Fatalf("got %v on connection %d", got, attempt+1)
		}
		location := at(1_000 - 50*float64(attempt))
		f.clock.advance(time.Second)
		stream.send(location, f.clock.Now())
		testenv.Eventually(t, patience, func() error {
			if got := f.lastPosition("ana"); got != fmt.Sprint(location.Latitude) {
				return fmt.Errorf("she is at %q", got)
			}
			return nil
		})
		_, err := stream.stream.Recv() // until the server closes it
		assertCode(t, "old connection", err, codes.Unavailable)
		f.refresh(tracker)
	}
	assertCode(t, "delivery", ana.deliver(d.ID.String()), codes.OK)
	f.assertStatus(d.OrderID, domain.StatusCompleted)
}

func TestDriverWhoDoesNotReadDelaysNobody(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	connected := func() float64 { return testenv.Metric(t, "larica_connected_drivers", nil) }
	nobody := connected()
	tracker := f.tracker()
	server := serve(t, f.service, tracker)
	stuck, stopStuck := make(chan struct{}), make(chan struct{})
	stream := server.called("ana").track()
	go func() {
		defer close(stuck)
		for { // one after the other, and never reads
			select {
			case <-stopStuck:
				return
			default:
				if stream.stream.Send(&deliveryv1.TrackRequest{}) != nil {
					return
				}
			}
		}
	}()

	bia := server.called("bia").track()
	bia.next()
	for range 3 {
		d := f.create()
		f.assign(d, "bia")
		f.refresh(tracker)
		if got := bia.next(); got.GetDeliveryId() != d.ID.String() {
			t.Fatalf("got %v", got)
		}
		if err := f.cancel(d.OrderID); err != nil {
			t.Fatal(err)
		}
		f.refresh(tracker)
		bia.next()
	}
	if got := connected() - nobody; got != 2 {
		t.Errorf("%v drivers connected, want 2", got)
	}

	// Neither do they delay the end.
	began := time.Now()
	server.stop()
	if elapsed := time.Since(began); elapsed >= service.ShutdownTimeout {
		t.Errorf("the server took %s to stop", elapsed)
	}
	_, err := bia.stream.Recv()
	assertCode(t, "stream", err, codes.Unavailable)
	close(stopStuck)
	<-stuck
	if got := connected() - nobody; got != 0 {
		t.Errorf("%v drivers still connected", got)
	}
}

func TestDriverDisconnects(t *testing.T) {
	f := newAssignment(t, testenv.SharedRedis(t))
	server := serve(t, f.service, f.tracker()).called("ana")
	polite := server.track()
	polite.next()
	if err := polite.stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if response, err := polite.stream.Recv(); !errors.Is(err, io.EOF) {
		t.Errorf("got %v, %v after the end", response, err)
	}

	ctx, cancel := context.WithCancel(server.context())
	stream, err := server.client.Track(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	connected := testenv.Metric(t, "larica_connected_drivers", nil)
	cancel()
	testenv.Eventually(t, patience, func() error {
		if testenv.Metric(t, "larica_connected_drivers", nil) != connected-1 {
			return errors.New("still connected")
		}
		return nil
	})
}
