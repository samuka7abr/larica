// Package telemetry follows an order through every service with OpenTelemetry.
package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/stats"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
)

const scope = "github.com/samuka7abr/larica"

// propagator is the W3C Trace Context, the format of the contract.
var propagator = propagation.TraceContext{}

// Setup starts the tracing of a service. Traces always exist, so that events
// and logs carry their IDs, but they are only sent somewhere if the standard
// variable OTEL_EXPORTER_OTLP_ENDPOINT is set.
//
// Spans are sent in the background. When the collector is slow or down they
// are dropped, and the service does not wait.
func Setup(ctx context.Context, service string) (shutdown func(context.Context) error, err error) {
	options := []trace.TracerProviderOption{
		trace.WithResource(resource.NewSchemaless(attribute.String("service.name", service))),
	}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			return nil, fmt.Errorf("create trace exporter: %w", err)
		}
		options = append(options, trace.WithBatcher(exporter))
	}
	provider := trace.NewTracerProvider(options...)
	otel.SetTracerProvider(provider)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		slog.Warn("telemetry failed", "error", err)
	}))
	return provider.Shutdown, nil
}

// Start starts a span as a child of the one in ctx.
func Start(ctx context.Context, name string, options ...oteltrace.SpanStartOption) (context.Context, oteltrace.Span) {
	return otel.Tracer(scope).Start(ctx, name, options...)
}

// End finishes a span, marking it as failed if there is an error.
func End(span oteltrace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

// Inject saves the trace of ctx in an event that is about to be stored.
func Inject(ctx context.Context, meta *commonv1.EventMetadata) {
	carrier := propagation.MapCarrier{}
	propagator.Inject(ctx, carrier)
	meta.Traceparent, meta.Tracestate = carrier["traceparent"], carrier["tracestate"]
}

// Extract continues the trace of an event. Without a valid one, ctx is
// returned as it is.
func Extract(ctx context.Context, meta *commonv1.EventMetadata) context.Context {
	return Continue(ctx, meta.GetTraceparent(), meta.GetTracestate())
}

// Continue is Extract for a trace that was stored apart from its event.
func Continue(ctx context.Context, traceparent, tracestate string) context.Context {
	return propagator.Extract(ctx, propagation.MapCarrier{
		"traceparent": traceparent,
		"tracestate":  tracestate,
	})
}

// HTTPHandler starts a trace for each request, except those of the
// infrastructure and those that stay open to follow an order: one span would
// last as long as the delivery. The trace sent by the client is only linked:
// anyone can call a public API.
func HTTPHandler(next http.Handler) http.Handler {
	return otelhttp.NewHandler(next, "http",
		otelhttp.WithPropagators(propagator),
		otelhttp.WithPublicEndpointFn(func(*http.Request) bool { return true }),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return !slices.Contains([]string{"/healthz", "/readyz", "/metrics"}, r.URL.Path) &&
				!strings.HasPrefix(r.URL.Path, "/tracking/")
		}),
	)
}

// GRPCHandler starts a trace for each call of the traced methods. As in
// HTTPHandler, the trace sent by the client is only linked.
func GRPCHandler(traced func(method string) bool) stats.Handler {
	return otelgrpc.NewServerHandler(
		otelgrpc.WithPropagators(propagator),
		otelgrpc.WithPublicEndpoint(),
		otelgrpc.WithFilter(func(info *stats.RPCTagInfo) bool { return traced(info.FullMethodName) }),
	)
}

// GRPCClientHandler traces the calls to another service and sends the trace
// with them.
func GRPCClientHandler() stats.Handler {
	return otelgrpc.NewClientHandler(otelgrpc.WithPropagators(propagator))
}

// LogHandler adds the trace of the context to every log.
func LogHandler(next slog.Handler) slog.Handler { return logHandler{next} }

type logHandler struct{ slog.Handler }

func (h logHandler) Handle(ctx context.Context, record slog.Record) error {
	if span := oteltrace.SpanContextFromContext(ctx); span.IsValid() {
		record.AddAttrs(slog.String("trace_id", span.TraceID().String()))
	}
	return h.Handler.Handle(ctx, record)
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return logHandler{h.Handler.WithAttrs(attrs)}
}

func (h logHandler) WithGroup(name string) slog.Handler { return logHandler{h.Handler.WithGroup(name)} }
