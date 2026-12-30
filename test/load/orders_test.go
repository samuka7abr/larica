// Package load_test runs the k6 scripts against a fake Order API, to prove
// that each limit makes the command fail. Needs Docker, not the environment.
package load_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/samuka7abr/larica/internal/order/adapters/memory"
	"github.com/samuka7abr/larica/internal/platform/auth"
)

const (
	image  = "grafana/k6:2.4.0"
	secret = "a-test-secret-that-is-long-enough-for-hs256"
	// thresholdsFailed is the exit code of k6 when a limit is violated.
	thresholdsFailed = 99
	// fakeHost stands for the address of the fake, known only when it listens.
	fakeHost = "{fake}"
)

// api is the part of the Order service that the script uses. An order is
// delivered on its second read, unless a fault says otherwise.
type api struct {
	stuck       bool          // the first order never ends
	failEvery   int           // every n-th creation answers 500
	createDelay time.Duration // how long a creation takes
	dropStreams bool          // a stream closes before the order ends

	mu       sync.Mutex
	requests int
	keys     map[string]bool
	reads    map[string]int
	ended    map[string]bool
	streams  map[string]int
	problems []string
}

func (a *api) handler(t *testing.T) http.Handler {
	t.Helper()
	tokens, err := auth.NewTokens(secret, auth.Customer, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	a.keys, a.reads, a.ended = map[string]bool{}, map[string]int{}, map[string]bool{}
	a.streams = map[string]int{}
	authorized := func(r *http.Request) bool {
		_, err := tokens.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		return err == nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var order struct {
			RestaurantID string `json:"restaurant_id"`
			Items        []struct {
				MenuItemID string `json:"menu_item_id"`
				Quantity   int    `json:"quantity"`
			} `json:"items"`
		}
		err := json.NewDecoder(r.Body).Decode(&order)
		// A real timer: the delay is what the latency limit measures.
		<-time.After(a.createDelay)

		a.mu.Lock()
		defer a.mu.Unlock()
		a.requests++
		key := r.Header.Get("Idempotency-Key")
		switch {
		case !authorized(r):
			a.reject(w, http.StatusUnauthorized, "bad token")
		case key == "" || a.keys[key]:
			a.reject(w, http.StatusBadRequest, "missing or repeated key "+key)
		case err != nil || len(order.Items) == 0:
			a.reject(w, http.StatusBadRequest, "bad body")
		case !onTheMenu(order.RestaurantID, order.Items[0].MenuItemID):
			a.reject(w, http.StatusUnprocessableEntity, "not on the menu")
		case a.failEvery > 0 && a.requests%a.failEvery == 0:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			a.keys[key] = true
			id := fmt.Sprintf("order-%d", len(a.keys))
			a.reads[id] = 0
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"id":%q,"status":"created"}`, id)
		}
	})
	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		id := r.PathValue("id")
		if _, ok := a.reads[id]; !ok || !authorized(r) {
			a.reject(w, http.StatusNotFound, "unknown order or bad token")
			return
		}
		a.reads[id]++
		status := "preparing"
		if (a.ended[id] || (a.streams[id] == 0 && a.reads[id] > 1)) && (!a.stuck || id != "order-1") {
			status, a.ended[id] = "delivered", true
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"status":%q}`, id, status)
	})
	// The gateway: it only knows the order after its events arrive, and closes
	// the stream when the order ends.
	mux.HandleFunc("GET /tracking/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		id := r.PathValue("id")
		if _, ok := a.reads[id]; !ok || !authorized(r) {
			a.reject(w, http.StatusNotFound, "unknown order or bad token on the stream")
			return
		}
		a.streams[id]++
		if a.streams[id] == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if a.dropStreams && a.streams[id] == 2 {
			_, _ = fmt.Fprint(w, ": keep-alive\n\n")
			return
		}
		if !a.stuck || id != "order-1" {
			a.ended[id] = true
			a.reads[id]++
		}
		_, _ = fmt.Fprint(w, "event: status\ndata: {}\n\n")
	})
	return mux
}

func onTheMenu(restaurant, item string) bool {
	return memory.Default()[restaurant].Items[item].Available
}

// reject records a request that the real service would refuse.
func (a *api) reject(w http.ResponseWriter, status int, problem string) {
	a.problems = append(a.problems, problem)
	w.WriteHeader(status)
}

// runK6 runs the orders script against the fake and returns the exit code.
func runK6(t *testing.T, fake *api, env map[string]string) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "0.0.0.0:0") //nolint:gosec // the container calls it
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(fake.handler(t))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	variables := map[string]string{
		"BASE_URL": "http://host.docker.internal:" + port, "JWT_SECRET": secret,
		"RATE": "5", "DURATION": "3s", "FINAL_TIMEOUT": "5", "K6_NO_USAGE_REPORT": "true",
	}
	for name, value := range env {
		variables[name] = strings.ReplaceAll(value, fakeHost, "http://host.docker.internal:"+port)
	}
	k6, err := testcontainers.Run(t.Context(), image,
		testcontainers.WithFiles(testcontainers.ContainerFile{
			HostFilePath: "orders.js", ContainerFilePath: "/scripts/orders.js", FileMode: 0o644,
		}),
		testcontainers.WithEnv(variables),
		testcontainers.WithCmd("run", "/scripts/orders.js"),
		testcontainers.WithHostConfigModifier(func(config *container.HostConfig) {
			config.ExtraHosts = append(config.ExtraHosts, "host.docker.internal:host-gateway")
		}),
		testcontainers.WithWaitStrategyAndDeadline(2*time.Minute, wait.ForExit()),
	)
	testcontainers.CleanupContainer(t, k6)
	if err != nil {
		t.Fatal(err)
	}
	// Waits for the handlers, so that the test can read the fake.
	server.Close()
	state, err := k6.State(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if t.Failed() || testing.Verbose() {
		logs, err := k6.Logs(t.Context())
		if err == nil {
			output, _ := io.ReadAll(logs)
			t.Log(string(output))
		}
	}
	return state.ExitCode
}

func TestEveryOrderIsFollowedToItsEnd(t *testing.T) {
	fake := &api{}
	if code := runK6(t, fake, nil); code != 0 {
		t.Fatalf("exit code %d, problems %v", code, fake.problems)
	}
	// 5 per second for 3 seconds. The first and the last may fall out.
	if n := len(fake.keys); n < 14 || n > 16 {
		t.Errorf("%d orders created", n)
	}
	if len(fake.ended) != len(fake.keys) {
		t.Errorf("%d of %d orders followed to the end", len(fake.ended), len(fake.keys))
	}
	if len(fake.problems) > 0 {
		t.Errorf("problems: %v", fake.problems)
	}
}

func TestOrderWithoutAFinalStateFails(t *testing.T) {
	// The wait for the last order outlives the 3 seconds of new orders.
	if code := runK6(t, &api{stuck: true}, nil); code != thresholdsFailed {
		t.Fatalf("exit code %d", code)
	}
}

func TestErrorsFail(t *testing.T) {
	if code := runK6(t, &api{failEvery: 5}, nil); code != thresholdsFailed {
		t.Fatalf("exit code %d", code)
	}
}

func TestLatencyLimit(t *testing.T) {
	slow := func() *api { return &api{createDelay: 400 * time.Millisecond} }
	if code := runK6(t, slow(), nil); code != thresholdsFailed {
		t.Errorf("slow creation: exit code %d", code)
	}
	// The smoke does not charge latency.
	if code := runK6(t, slow(), map[string]string{"CHECK_LATENCY": "false"}); code != 0 {
		t.Errorf("slow creation without the limit: exit code %d", code)
	}
}

func TestOrdersAreTrackedOverTheStream(t *testing.T) {
	fake := &api{}
	if code := runK6(t, fake, map[string]string{"TRACKING_URL": fakeHost}); code != 0 {
		t.Fatalf("exit code %d, problems %v", code, fake.problems)
	}
	if len(fake.keys) == 0 || len(fake.ended) != len(fake.keys) {
		t.Errorf("%d of %d orders followed to the end", len(fake.ended), len(fake.keys))
	}
	if len(fake.streams) != len(fake.keys) {
		t.Errorf("%d of %d orders followed over the stream", len(fake.streams), len(fake.keys))
	}
	// One stream while the gateway does not know the order, one until it ends.
	for id, n := range fake.streams {
		if n != 2 {
			t.Errorf("%s: %d streams", id, n)
		}
	}
}

func TestStreamThatClosesEarlyIsOpenedAgain(t *testing.T) {
	fake := &api{dropStreams: true}
	if code := runK6(t, fake, map[string]string{"TRACKING_URL": fakeHost}); code != 0 {
		t.Fatalf("exit code %d, problems %v", code, fake.problems)
	}
	if len(fake.keys) == 0 || len(fake.ended) != len(fake.keys) {
		t.Errorf("%d of %d orders followed to the end", len(fake.ended), len(fake.keys))
	}
	for id, n := range fake.streams {
		if n != 3 {
			t.Errorf("%s: %d streams", id, n)
		}
	}
}

func TestTrackedOrderWithoutAFinalStateFails(t *testing.T) {
	code := runK6(t, &api{stuck: true}, map[string]string{"TRACKING_URL": fakeHost})
	if code != thresholdsFailed {
		t.Fatalf("exit code %d", code)
	}
}
