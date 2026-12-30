package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/realtime/adapters/httpapi"
	"github.com/samuka7abr/larica/internal/realtime/adapters/positions"
	"github.com/samuka7abr/larica/internal/realtime/app"
	"github.com/samuka7abr/larica/internal/realtime/domain"
)

const patience = 10 * time.Second

var at = time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)

type gateway struct {
	t       *testing.T
	orders  *app.Orders
	id      uuid.UUID // an order of alice, waiting for the restaurant
	token   string
	stop    context.CancelFunc
	handler http.Handler
}

// newGateway has a hub that does not run: there are no positions.
func newGateway(t *testing.T, timing httpapi.Timing) *gateway {
	t.Helper()
	return newGatewayWith(t, timing, positions.NewHub(nil))
}

func newGatewayWith(t *testing.T, timing httpapi.Timing, hub *positions.Hub) *gateway {
	t.Helper()
	tokens, err := auth.NewTokens(rand.Text()+rand.Text(), auth.Customer, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue("alice", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	stopping, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	g := &gateway{t: t, orders: app.NewOrders(time.Now), id: uuid.New(), token: token, stop: stop}
	g.change("pending_payment", "awaiting_restaurant", "")
	// With the wrapper of every service.
	follow := func(order uuid.UUID) httpapi.Follower { return hub.Follow(order) }
	g.handler = telemetry.HTTPHandler(httpapi.New(stopping, g.orders, follow, tokens, time.Now, timing, nil))
	return g
}

func (g *gateway) change(previous, current domain.Status, reason string) {
	g.orders.ChangeStatus(g.id, at, domain.StatusChange{CustomerID: "alice", Previous: previous, Current: current, CancelReason: reason})
}

func (g *gateway) request(url string) *http.Request {
	g.t.Helper()
	request, err := http.NewRequestWithContext(g.t.Context(), http.MethodGet, url+"/tracking/orders/"+g.id.String(), nil)
	if err != nil {
		g.t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+g.token)
	return request
}

// waitClients counts the clients of every test, so none of them is parallel.
func waitClients(t *testing.T, want float64) {
	t.Helper()
	testenv.Eventually(t, patience, func() error {
		if got := testenv.Metric(t, "larica_tracking_clients", nil); got != want {
			return fmt.Errorf("%v clients, want %v", got, want)
		}
		return nil
	})
}

func TestStreamFormat(t *testing.T) {
	g := newGateway(t, httpapi.DefaultTiming)
	server := httptest.NewServer(g.handler)
	defer server.Close()
	response, err := http.DefaultClient.Do(g.request(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if got := response.Header.Get("Content-Type"); response.StatusCode != http.StatusOK || got != "text/event-stream" {
		t.Fatalf("got %s, %s", response.Status, got)
	}

	g.change("awaiting_restaurant", "preparing", "")
	g.orders.SetRoute(g.id, at, domain.Route{Pickup: domain.Point{Latitude: 1, Longitude: 2}, Dropoff: domain.Point{Latitude: 3, Longitude: 4}})
	g.orders.DriverNearby(g.id, at) // before the status that it needs
	g.change("preparing", "driver_assigned", "")
	g.change("driver_assigned", "picked_up", "")
	g.change("picked_up", "refunding", "no_driver_available") // not in the diagram, but the longest answer
	g.change("refunding", "cancelled", "no_driver_available")
	got, err := io.ReadAll(response.Body) // the end of the order closes the stream
	if err != nil {
		t.Fatal(err)
	}
	const route = `"pickup":{"latitude":1,"longitude":2},"dropoff":{"latitude":3,"longitude":4},"updated_at":"2026-12-28T20:00:00Z"}`
	want := strings.Join([]string{
		"event: status\nid: awaiting_restaurant\ndata: {\"status\":\"awaiting_restaurant\",\"updated_at\":\"2026-12-28T20:00:00Z\"}\n\n",
		"event: status\nid: preparing\ndata: {\"status\":\"preparing\",\"updated_at\":\"2026-12-28T20:00:00Z\"}\n\n",
		"event: status\nid: driver_assigned\ndata: {\"status\":\"driver_assigned\"," + route + "\n\n",
		"event: status\nid: picked_up\ndata: {\"status\":\"picked_up\"," + route + "\n\n",
		"event: nearby\nid: picked_up+nearby\ndata: {}\n\n",
		"event: status\nid: refunding\ndata: {\"status\":\"refunding\",\"cancel_reason\":\"no_driver_available\"," + route + "\n\n",
		"event: status\nid: cancelled\ndata: {\"status\":\"cancelled\",\"cancel_reason\":\"no_driver_available\"," + route + "\n\n",
	}, "")
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestStreamOutlivesTheReadTimeout(t *testing.T) {
	const readTimeout = 100 * time.Millisecond
	g := newGateway(t, httpapi.Timing{KeepAlive: readTimeout, WriteTimeout: patience})
	server := httptest.NewUnstartedServer(g.handler)
	server.Config.ReadTimeout = readTimeout
	server.Start()
	defer server.Close()
	response, err := http.DefaultClient.Do(g.request(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()

	lines := bufio.NewScanner(response.Body)
	for comments := 0; comments < 5; {
		if !lines.Scan() {
			t.Fatalf("the stream ended after %d comments: %v", comments, lines.Err())
		}
		if strings.HasPrefix(lines.Text(), ":") {
			comments++
		}
	}
	waitClients(t, 1)
	_ = response.Body.Close() // the customer leaves
	waitClients(t, 0)
}

// pipe is a listener with one connection that has no buffers, so that a client
// that stops reading blocks the server at once.
type pipe struct{ connections chan net.Conn }

func (p *pipe) Accept() (net.Conn, error) {
	connection, ok := <-p.connections
	if !ok {
		return nil, net.ErrClosed
	}
	return connection, nil
}
func (p *pipe) Close() error   { return nil }
func (p *pipe) Addr() net.Addr { return &net.TCPAddr{} }

// connectWithoutReading returns once the server is blocked on the first event.
// The function it returns reads the stream from there on.
func (g *gateway) connectWithoutReading() (resume func() *reader) {
	g.t.Helper()
	server, client := net.Pipe()
	listener := &pipe{connections: make(chan net.Conn, 1)}
	listener.connections <- server
	httpServer := httptest.NewUnstartedServer(g.handler)
	httpServer.Listener = listener
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := httpServer.Config.Serve(listener); !errors.Is(err, net.ErrClosed) {
			g.t.Error(err)
		}
	}()
	g.t.Cleanup(func() { _ = client.Close(); close(listener.connections); <-done })

	if err := g.request("http://gateway").Write(client); err != nil {
		g.t.Fatal(err)
	}
	first := make([]byte, 1)
	if _, err := client.Read(first); err != nil {
		g.t.Fatal(err)
	}
	waitClients(g.t, 1)
	return func() *reader {
		g.t.Helper()
		all := io.MultiReader(bytes.NewReader(first), client)
		response, err := http.ReadResponse(bufio.NewReader(all), nil)
		if err != nil {
			g.t.Fatal(err)
		}
		g.t.Cleanup(func() { _ = client.Close(); _ = response.Body.Close() })
		return &reader{g.t, bufio.NewScanner(response.Body)}
	}
}

func TestClientThatDoesNotReadIsDropped(t *testing.T) {
	g := newGateway(t, httpapi.Timing{KeepAlive: time.Hour, WriteTimeout: 200 * time.Millisecond})
	g.connectWithoutReading()
	waitClients(t, 0)
}

func TestClientThatDoesNotReadDoesNotHoldTheStop(t *testing.T) {
	g := newGateway(t, httpapi.Timing{KeepAlive: time.Hour, WriteTimeout: time.Hour})
	g.connectWithoutReading()
	g.stop()
	waitClients(t, 0)
}
