package service_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().String()
}

func get(ctx context.Context, address, path string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
	if err != nil {
		return 0, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, err
	}
	return response.StatusCode, response.Body.Close()
}

func TestReadyFromTheEndOfTheStartToTheBeginningOfTheStop(t *testing.T) {
	address := freeAddress(t)
	t.Setenv("METRICS_ADDR", address)
	expect := func(path string, want int) {
		t.Helper()
		testenv.Eventually(t, 5*time.Second, func() error {
			if got, err := get(t.Context(), address, path); err != nil || got != want {
				return fmt.Errorf("%s: got %d, %w, want %d", path, got, err, want)
			}
			return nil
		})
	}

	started, drained := make(chan struct{}), make(chan struct{})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	finished := make(chan error, 1)
	go func() {
		finished <- service.Observed(ctx, "test", func(ctx context.Context, ready func()) error {
			<-started // the migrations
			ready()
			<-ctx.Done()
			<-drained // the requests in progress
			return ctx.Err()
		})
	}()

	expect("/healthz", http.StatusOK)
	expect("/readyz", http.StatusServiceUnavailable)
	close(started)
	expect("/readyz", http.StatusOK)
	stop()
	expect("/readyz", http.StatusServiceUnavailable)
	expect("/healthz", http.StatusOK) // stopping is not a reason to be killed
	close(drained)
	if err := <-finished; err == nil {
		t.Error("the reason of the stop was lost")
	}
	if _, err := get(t.Context(), address, "/healthz"); err == nil {
		t.Error("the port still answers after the service stopped")
	}
}

func TestServiceStopsIfItsMetricsPortFails(t *testing.T) {
	taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	t.Setenv("METRICS_ADDR", taken.Addr().String())

	stopped := false
	err = service.Observed(t.Context(), "test", func(ctx context.Context, _ func()) error {
		<-ctx.Done()
		stopped = true
		return ctx.Err()
	})
	if err == nil || !stopped {
		t.Fatalf("got %v, stopped = %v", err, stopped)
	}
}

func TestReadyIsCalledWhenThePortAnswers(t *testing.T) {
	address := freeAddress(t)
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	called := false
	err := service.ServeHTTP(ctx, address, handler, func() {
		called = true
		connection, err := new(net.Dialer).DialContext(ctx, "tcp", address)
		if err != nil {
			t.Error(err)
		} else {
			_ = connection.Close()
		}
		stop()
	})
	if err != nil || !called {
		t.Fatalf("got %v, called = %v", err, called)
	}
}
