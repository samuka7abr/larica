package rpc_test

import (
	"context"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const secret = "a-secret-that-is-only-used-in-tests"

// fake answers with functions. The health service has both kinds of method.
type fake struct {
	grpc_health_v1.UnimplementedHealthServer
	unary  func(ctx context.Context)
	stream func(ctx context.Context)
}

func (f *fake) Check(ctx context.Context, _ *grpc_health_v1.HealthCheckRequest) (*grpc_health_v1.HealthCheckResponse, error) {
	f.unary(ctx)
	return &grpc_health_v1.HealthCheckResponse{}, nil
}

func (f *fake) Watch(_ *grpc_health_v1.HealthCheckRequest, stream grpc.ServerStreamingServer[grpc_health_v1.HealthCheckResponse]) error {
	f.stream(stream.Context())
	return nil
}

func issue(t *testing.T, audience auth.Audience, subject string) string {
	t.Helper()
	return issueFor(t, audience, subject, time.Hour)
}

func issueFor(t *testing.T, audience auth.Audience, subject string, ttl time.Duration) string {
	t.Helper()
	tokens, err := auth.NewTokens(secret, audience, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(subject, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// serve returns a client, and a function that stops the server and returns the
// result of Serve.
func serve(t *testing.T, methods *fake) (client grpc_health_v1.HealthClient, stop func() error) {
	t.Helper()
	tokens, err := auth.NewTokens(secret, auth.Driver, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	address := testenv.FreeAddress(t)
	ctx, cancel := context.WithCancel(t.Context())
	ready, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		register := func(r grpc.ServiceRegistrar) { grpc_health_v1.RegisterHealthServer(r, methods) }
		err = rpc.Serve(ctx, address, tokens, register, func() { close(ready) })
	}()
	stop = func() error { cancel(); <-stopped; return err }
	t.Cleanup(func() { _ = stop() })
	select {
	case <-ready:
	case <-stopped:
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return grpc_health_v1.NewHealthClient(connection), stop
}

func as(ctx context.Context, authorization string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", authorization)
}

func watch(ctx context.Context, client grpc_health_v1.HealthClient) error {
	stream, err := client.Watch(ctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		return err
	}
	_, err = stream.Recv()
	return err
}

func TestOnlyDriversGetIn(t *testing.T) {
	var subjects []string
	remember := func(ctx context.Context) { subjects = append(subjects, rpc.Subject(ctx)) }
	client, _ := serve(t, &fake{unary: remember, stream: remember})
	driver := issue(t, auth.Driver, "ana")

	for name, ctx := range map[string]context.Context{
		"no token":    t.Context(),
		"customer":    as(t.Context(), "Bearer "+issue(t, auth.Customer, "ana")),
		"other login": as(t.Context(), "Basic "+driver),
		"two tokens":  as(as(t.Context(), "Bearer "+driver), "Bearer "+driver),
	} {
		_, err := client.Check(ctx, &grpc_health_v1.HealthCheckRequest{})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: unary got %v", name, err)
		}
		if err := watch(ctx, client); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: stream got %v", name, err)
		}
	}
	if len(subjects) != 0 {
		t.Fatalf("%v got in", subjects)
	}

	ctx := as(t.Context(), "Bearer "+driver)
	if _, err := client.Check(ctx, &grpc_health_v1.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	_ = watch(ctx, client) // io.EOF
	if len(subjects) != 2 || subjects[0] != "ana" || subjects[1] != "ana" {
		t.Fatalf("got %v", subjects)
	}
}

func TestStopWaitsForCallsAndEndsStreams(t *testing.T) {
	begun, finish := make(chan struct{}, 2), make(chan struct{})
	client, stop := serve(t, &fake{
		unary:  func(context.Context) { begun <- struct{}{}; <-finish },
		stream: func(ctx context.Context) { begun <- struct{}{}; <-ctx.Done() },
	})
	ctx := as(t.Context(), "Bearer "+issue(t, auth.Driver, "ana"))
	call, stream, stopped := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { _, err := client.Check(ctx, &grpc_health_v1.HealthCheckRequest{}); call <- err }()
	go func() { stream <- watch(ctx, client) }()
	<-begun
	<-begun

	began := time.Now()
	go func() { stopped <- stop() }()
	if err := <-stream; status.Code(err) != codes.Unavailable {
		t.Errorf("stream ended with %v", err)
	}
	select {
	case err := <-stopped:
		t.Errorf("stopped during a call: %v", err)
	default:
	}
	close(finish)
	if err := <-call; err != nil {
		t.Errorf("the call in progress was lost: %v", err)
	}
	if err := <-stopped; err != nil || time.Since(began) >= service.ShutdownTimeout {
		t.Errorf("got %v after %s", err, time.Since(began))
	}
}

func TestStreamEndsWithTheToken(t *testing.T) {
	client, _ := serve(t, &fake{stream: func(ctx context.Context) { <-ctx.Done() }})
	const ttl = 2 * time.Second // the token has no fractions of a second
	began := time.Now()
	err := watch(as(t.Context(), "Bearer "+issueFor(t, auth.Driver, "ana", ttl)), client)
	if status.Code(err) != codes.Unauthenticated || time.Since(began) > ttl+time.Second {
		t.Errorf("ended with %v after %s", err, time.Since(began))
	}

	// The deadline of the client is another matter.
	ctx, cancel := context.WithTimeout(as(t.Context(), "Bearer "+issue(t, auth.Driver, "ana")), 100*time.Millisecond)
	defer cancel()
	if err := watch(ctx, client); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("got %v", err)
	}
}

func TestOnlyCallsAreTraced(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(trace.NewTracerProvider(trace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	client, stop := serve(t, &fake{unary: func(context.Context) {}, stream: func(context.Context) {}})

	ctx := as(t.Context(), "Bearer "+issue(t, auth.Driver, "ana"))
	_ = watch(ctx, client)
	if _, err := client.Check(ctx, &grpc_health_v1.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if spans := recorder.Ended(); len(spans) != 1 || spans[0].Name() != "grpc.health.v1.Health/Check" {
		t.Fatalf("got %d spans: %v", len(spans), spans)
	}
}

func TestPortInUse(t *testing.T) {
	taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	err = rpc.Serve(t.Context(), taken.Addr().String(), nil, func(grpc.ServiceRegistrar) {}, func() { t.Error("ready") })
	if err == nil {
		t.Fatal("served")
	}
}
