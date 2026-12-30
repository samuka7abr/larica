package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery/adapters/grpcapi"
	"github.com/samuka7abr/larica/internal/delivery/adapters/pg"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// driver calls the real server with a real token.
type driver struct {
	t      *testing.T
	client deliveryv1.DriverServiceClient
	tokens *auth.Tokens
	name   string
	stop   func() // stops the server
}

func (f *fixture) driver(name string) driver {
	f.t.Helper()
	return serve(f.t, f.service, nil).called(name) // without Track
}

// serve starts one instance of the server.
func serve(t *testing.T, service *app.Service, tracker *app.Tracker, options ...grpc.ServerOption) driver {
	t.Helper()
	tokens, err := auth.NewTokens("a-secret-that-is-only-used-in-tests", auth.Driver, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	address := testenv.FreeAddress(t)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := rpc.Serve(ctx, address, tokens, grpcapi.Register(service, tracker), func() {}, options...); err != nil {
			t.Error(err)
		}
	}()
	stop := func() { cancel(); <-stopped }
	t.Cleanup(stop)
	connection, err := grpc.NewClient(address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.WaitForReady(true)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return driver{t: t, client: deliveryv1.NewDriverServiceClient(connection), tokens: tokens, stop: stop}
}

func (d driver) called(name string) driver { d.name = name; return d }

func (d driver) context() context.Context {
	token, err := d.tokens.Issue(d.name, time.Hour)
	if err != nil {
		d.t.Error(err)
	}
	return metadata.AppendToOutgoingContext(d.t.Context(), "authorization", "Bearer "+token)
}

func (d driver) pickUp(id string) error {
	_, err := d.client.ConfirmPickup(d.context(), &deliveryv1.ConfirmPickupRequest{DeliveryId: id})
	return err
}

func (d driver) deliver(id string) error {
	_, err := d.client.ConfirmDelivery(d.context(), &deliveryv1.ConfirmDeliveryRequest{DeliveryId: id})
	return err
}

func assertCode(t *testing.T, name string, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Errorf("%s: got %v, want %s", name, err, want)
	}
}

func TestRepeatedConfirmationsPublishOneEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ana := f.driver("ana")
	d := f.create()
	f.assign(d, "ana")

	for _, err := range together(4, func(int) error { return ana.pickUp(d.ID.String()) }) {
		assertCode(t, "pickup", err, codes.OK)
	}
	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.picked_up")
	for _, err := range together(4, func(int) error { return ana.deliver(d.ID.String()) }) {
		assertCode(t, "delivery", err, codes.OK)
	}
	assertCode(t, "pickup repeated after the end", ana.pickUp(d.ID.String()), codes.OK)
	f.assertStatus(d.OrderID, domain.StatusCompleted)
	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.picked_up", "delivery.completed")
	f.assign(f.create(), "ana") // free again
}

func TestDriverLearnsNothingAboutOtherDeliveries(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	bia := f.driver("bia")
	theirs, waiting := f.create(), f.create()
	f.assign(theirs, "ana")

	want := status.Convert(bia.pickUp(uuid.NewString()))
	if want.Code() != codes.NotFound {
		t.Fatalf("unknown delivery: got %s", want)
	}
	for name, id := range map[string]string{
		"of another driver": theirs.ID.String(), "without a driver": waiting.ID.String(), "malformed": "1",
	} {
		for call, err := range map[string]error{"pickup": bia.pickUp(id), "delivery": bia.deliver(id)} {
			if got := status.Convert(err); got.Code() != want.Code() || got.Message() != want.Message() {
				t.Errorf("%s of a delivery %s: got %s, want %s", call, name, got, want)
			}
		}
	}
	f.assertStatus(theirs.OrderID, domain.StatusAssigned)
	f.assertTypes(theirs.OrderID, "delivery.assigned")
}

func TestDriverWhoLostTheDeliveryIsTold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ana := f.driver("ana")

	d := f.create()
	f.assign(d, "ana")
	assertCode(t, "delivery before the pickup", ana.deliver(d.ID.String()), codes.FailedPrecondition)
	if err := f.cancel(d.OrderID); err != nil {
		t.Fatal(err)
	}
	assertCode(t, "pickup after the cancellation", ana.pickUp(d.ID.String()), codes.FailedPrecondition)
	assertCode(t, "delivery after the cancellation", ana.deliver(d.ID.String()), codes.FailedPrecondition)
	f.assertTypes(d.OrderID, "delivery.assigned")

	d = f.create()
	f.assign(d, "ana")
	err := pgx.BeginFunc(t.Context(), f.pool, func(tx pgx.Tx) error {
		late, err := pg.In(tx).Lock(t.Context(), d.ID)
		if err != nil {
			return err
		}
		if _, err := late.TakeBack(late.Deadline); err != nil {
			return err
		}
		return pg.In(tx).Update(t.Context(), late)
	})
	if err != nil {
		t.Fatal(err)
	}
	assertCode(t, "pickup while another driver is searched", ana.pickUp(d.ID.String()), codes.FailedPrecondition)
	f.assign(d, "bia")
	assertCode(t, "pickup after another driver was found", ana.pickUp(d.ID.String()), codes.FailedPrecondition)
	assertCode(t, "pickup by the new driver", ana.called("bia").pickUp(d.ID.String()), codes.OK)
}

// The lock of the delivery decides. A pickup that comes first counts, although
// the order is already being refunded.
func TestPickupAndCancellationAtTheSameTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ana := f.driver("ana")
	for name, test := range map[string]struct {
		pickupFirst bool
		code        codes.Code
		events      []string
	}{
		"pickup wins":       {true, codes.OK, []string{"delivery.assigned", "delivery.picked_up"}},
		"cancellation wins": {false, codes.FailedPrecondition, []string{"delivery.assigned"}},
	} {
		d := f.create()
		f.assign(d, "ana")

		// Both wait for this lock, in the order they arrived.
		holder, err := f.pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pg.In(holder).Lock(t.Context(), d.ID); err != nil {
			t.Fatal(err)
		}
		pickup, cancellation := make(chan error, 1), make(chan error, 1)
		attempts := []func(){
			func() { cancellation <- f.cancel(d.OrderID) },
			func() { pickup <- ana.pickUp(d.ID.String()) },
		}
		if test.pickupFirst {
			attempts[0], attempts[1] = attempts[1], attempts[0]
		}
		for i, attempt := range attempts {
			go attempt()
			f.waitBlocked(i + 1)
		}
		if err := holder.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}

		assertCode(t, name, <-pickup, test.code)
		if err := <-cancellation; err != nil {
			t.Errorf("%s: %v", name, err)
		}
		f.assertStatus(d.OrderID, domain.StatusCancelled)
		f.assertTypes(d.OrderID, test.events...)
	}
}

// waitBlocked waits until n transactions are waiting for a lock.
func (f *fixture) waitBlocked(n int) {
	f.t.Helper()
	testenv.Eventually(f.t, patience, func() error {
		const query = "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'"
		var blocked int
		if err := f.pool.QueryRow(f.t.Context(), query).Scan(&blocked); err != nil {
			return err
		}
		if blocked != n {
			return fmt.Errorf("%d transactions blocked, want %d", blocked, n)
		}
		return nil
	})
}

func TestCallsHaveTheirOwnTraceAndTheEventsThatOfTheOrder(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(trace.NewTracerProvider(trace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	f := newFixture(t)
	ana := f.driver("ana")
	d := f.create()
	f.assign(d, "ana")
	assertCode(t, "pickup", ana.pickUp(d.ID.String()), codes.OK)
	assertCode(t, "delivery", ana.deliver(d.ID.String()), codes.OK)

	f.assertTypes(d.OrderID, "delivery.assigned", "delivery.picked_up", "delivery.completed")
	for _, event := range f.published(d.OrderID) {
		if got := event.GetMetadata().GetTraceparent(); got != parent {
			t.Errorf("%s has traceparent %q, want %q", event.GetMetadata().GetType(), got, parent)
		}
	}
	calls := 0
	for _, span := range recorder.Started() {
		if span.SpanKind() != oteltrace.SpanKindServer {
			continue // from the containers
		}
		calls++
		if span.SpanContext().TraceID().String() == traceID {
			t.Errorf("call %s is in the trace of the order", span.Name())
		}
	}
	if calls != 2 {
		t.Errorf("%d calls traced, want 2", calls)
	}
}
