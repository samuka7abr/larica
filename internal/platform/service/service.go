// Package service has what every process needs to start and stop.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

const (
	healthCheckTimeout = 2 * time.Second
	readTimeout        = 10 * time.Second
	flushTimeout       = 3 * time.Second
)

// ShutdownTimeout limits how long a server waits for the requests in progress.
const ShutdownTimeout = 10 * time.Second

// Run is a service. It calls ready once, when it can do its work.
type Run func(ctx context.Context, ready func()) error

// Main runs the service until it fails or receives SIGINT or SIGTERM. Called
// as "<service> healthcheck", it only asks the running service if it is well.
func Main(name string, run Run) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthCheck(ctx, os.Getenv("HTTP_ADDR")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1) //nolint:gocritic // stop has nothing left to release
		}
		return
	}

	slog.SetDefault(slog.New(telemetry.LogHandler(slog.NewJSONHandler(os.Stdout, nil))).With("service", name))
	slog.InfoContext(ctx, "starting")
	if err := observed(ctx, name, run); err != nil && !errors.Is(err, context.Canceled) {
		slog.ErrorContext(ctx, "stopped", "error", err)
		os.Exit(1)
	}
	slog.InfoContext(ctx, "stopped")
}

// observed runs the service with tracing and, if METRICS_ADDR is set, metrics.
// It sends the last spans before returning.
func observed(ctx context.Context, name string, run Run) error {
	flush, err := telemetry.Setup(ctx, name)
	if err != nil {
		return err
	}
	defer func() {
		flushing, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
		defer cancel()
		if err := flush(flushing); err != nil {
			slog.WarnContext(ctx, "last spans not sent", "error", err)
		}
	}()
	address := os.Getenv("METRICS_ADDR")
	if address == "" {
		return run(ctx, func() {})
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var up atomic.Bool
	ready := func() bool { return up.Load() && ctx.Err() == nil }
	// The metrics port outlives the service, to answer while it stops.
	return RunAll(context.WithoutCancel(ctx),
		func(context.Context) error { return run(ctx, func() { up.Store(true) }) },
		func(serving context.Context) error {
			defer cancel()
			return ServeHTTP(serving, address, telemetry.MetricsHandler(ready), func() {})
		},
	)
}

// Env returns a required environment variable.
func Env(name string) (string, error) {
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("environment variable %s is required", name)
	}
	return value, nil
}

// EnvOr parses an optional environment variable.
func EnvOr[T any](name string, fallback T, parse func(string) (T, error)) (T, error) {
	text := os.Getenv(name)
	if text == "" {
		return fallback, nil
	}
	value, err := parse(text)
	if err != nil {
		return fallback, fmt.Errorf("environment variable %s: %w", name, err)
	}
	return value, nil
}

// Rate parses a number for EnvOr.
func Rate(text string) (float64, error) { return strconv.ParseFloat(text, 64) }

// ServeHTTP serves until ctx is done, then waits for the requests in progress.
// It calls ready when the port accepts connections.
func ServeHTTP(ctx context.Context, address string, handler http.Handler, ready func()) error {
	server := &http.Server{
		Handler:           telemetry.HTTPHandler(handler),
		ReadHeaderTimeout: readTimeout,
		ReadTimeout:       readTimeout,
	}
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	ready()

	select {
	case err := <-failed:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		return fmt.Errorf("shut down HTTP: %w", err)
	}
	return nil
}

func healthCheck(ctx context.Context, address string) error {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("HTTP_ADDR: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	url := "http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) //nolint:gosec // always the local service
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request) //nolint:gosec // same
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s", response.Status)
	}
	return nil
}

// RunAll runs every task until one of them ends, then stops the others. It
// returns when all of them have finished.
func RunAll(ctx context.Context, tasks ...func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, len(tasks))
	for _, task := range tasks {
		go func() { results <- task(ctx) }()
	}
	var first error
	for i := range tasks {
		err := <-results
		if i == 0 {
			first = err // the others usually report just the cancellation
			cancel()
		}
	}
	return first
}
