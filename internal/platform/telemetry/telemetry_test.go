package telemetry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

func setup(t *testing.T) (shutdown func(context.Context) error) {
	t.Helper()
	shutdown, err := telemetry.Setup(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	return shutdown
}

func TestTraceTravelsInTheMetadata(t *testing.T) {
	setup(t)
	ctx, span := telemetry.Start(t.Context(), "producer")
	defer span.End()
	meta := &commonv1.EventMetadata{}
	telemetry.Inject(ctx, meta)

	got := trace.SpanContextFromContext(telemetry.Extract(t.Context(), meta))
	if got.TraceID() != span.SpanContext().TraceID() || got.SpanID() != span.SpanContext().SpanID() || !got.IsRemote() {
		t.Fatalf("got %+v, want the context of %+v", got, span.SpanContext())
	}
}

func TestMissingOrInvalidContextStartsANewTrace(t *testing.T) {
	setup(t)
	for _, traceparent := range []string{"", "garbage", "00-00000000000000000000000000000000-0000000000000000-01"} {
		ctx := telemetry.Extract(t.Context(), &commonv1.EventMetadata{Traceparent: traceparent})
		_, span := telemetry.Start(ctx, "consumer")
		if !span.SpanContext().IsValid() {
			t.Errorf("%q: no trace", traceparent)
		}
		span.End()
	}
	telemetry.Extract(t.Context(), nil) // an event without metadata must not panic
}

func TestLogsHaveTheTrace(t *testing.T) {
	setup(t)
	var output bytes.Buffer
	log := slog.New(telemetry.LogHandler(slog.NewJSONHandler(&output, nil))).With("service", "test")
	ctx, span := telemetry.Start(t.Context(), "work")
	defer span.End()

	for _, tt := range []struct {
		ctx  context.Context
		want any
	}{{ctx, span.SpanContext().TraceID().String()}, {t.Context(), nil}} {
		output.Reset()
		log.InfoContext(tt.ctx, "message")
		var line map[string]any
		if err := json.Unmarshal(output.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		if line["trace_id"] != tt.want || line["service"] != "test" {
			t.Errorf("got %v, want trace %v", line, tt.want)
		}
	}
}

func TestRequestsStartATrace(t *testing.T) {
	setup(t)
	const outsider = "0af7651916cd43dd8448eb211c80319c"
	var got trace.SpanContext
	handler := telemetry.HTTPHandler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = trace.SpanContextFromContext(r.Context())
	}))
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/orders", nil)
	request.Header.Set("Traceparent", "00-"+outsider+"-b7ad6b7169203331-01")
	handler.ServeHTTP(httptest.NewRecorder(), request)
	// Whoever is outside must not choose the trace of an order.
	if !got.IsValid() || got.TraceID().String() == outsider {
		t.Fatalf("got trace %s", got.TraceID())
	}
}

func TestUnreachableCollectorDoesNotGetInTheWay(t *testing.T) {
	// A collector that accepts the connection and never answers.
	release := make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer collector.Close()
	defer close(release)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)

	shutdown := setup(t)
	started := time.Now()
	for range 10_000 { // more than the queue holds
		_, span := telemetry.Start(t.Context(), "work")
		span.End()
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("the spans took %s", elapsed)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := shutdown(ctx); err == nil {
		t.Error("the shutdown did not report the spans it lost")
	}
}

func TestOpenConnectionsHaveNoTrace(t *testing.T) {
	setup(t)
	handler := telemetry.HTTPHandler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if trace.SpanContextFromContext(r.Context()).IsValid() {
			t.Error("the stream is a span")
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/tracking/orders/1", nil))
}
