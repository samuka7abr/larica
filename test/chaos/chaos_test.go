//go:build chaos || kindchaos

// Package chaos_test breaks the system on purpose, one failure per test, while
// orders are being created, and then judges the whole system with the verifier
// of the invariants (docs/M4.md). "make chaos" does it to the Compose
// environment, and "make kind-chaos" to a kind cluster, in the kind_* files.
package chaos_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/invariants"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// Where the system under test listens. The defaults are those of Compose.
var (
	api      = fromEnv("CHAOS_API", "http://localhost:8080")
	broker   = fromEnv("CHAOS_BROKER", "localhost:9092")
	postgres = fromEnv("CHAOS_POSTGRES", "localhost:5432")
)

func fromEnv(name, otherwise string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return otherwise
}

const (
	// Orders created per second while the system is being broken.
	rate = 2
	// How long the system has to hold again after a failure (docs/M4.md).
	recovery = 5 * time.Minute
)

// compose runs "docker compose" at the root of the repository and returns what
// it printed. It also works during the cleanup of a test.
func compose(t *testing.T, environment []string, arguments ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "docker", append([]string{"compose"}, arguments...)...)
	command.Dir = "../.."
	command.Env = append(os.Environ(), environment...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Errorf("docker compose %v: %v\n%s%s", arguments, err, output, &stderr)
	}
	return string(output)
}

// restorer starts the service again, and waits for it, once: when called or at
// the end of the test, whatever happens first.
func restorer(t *testing.T, service string) (restore func()) {
	t.Helper()
	restore = sync.OnceFunc(func() {
		t.Helper()
		compose(t, nil, "up", "--detach", "--no-build", "--no-deps", "--wait", service)
	})
	t.Cleanup(restore)
	return restore
}

// requireDown fails if the failure had no effect on the container.
func requireDown(t *testing.T, service string) {
	t.Helper()
	testenv.Eventually(t, 30*time.Second, func() error {
		state := strings.TrimSpace(compose(t, nil, "ps", "--all", "--format", "{{.State}}", service))
		if state != "exited" {
			return fmt.Errorf("%s is %q, want it stopped", service, state)
		}
		return nil
	})
}

func token(t *testing.T) string {
	t.Helper()
	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"), auth.Customer, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := tokens.Issue("chaos", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// call sends one request to the Order API and decodes the order in the answer.
func call(ctx context.Context, method, path, bearer, body string) (code int, id, status string, err error) {
	r, err := http.NewRequestWithContext(ctx, method, api+path, strings.NewReader(body))
	if err != nil {
		return 0, "", "", err
	}
	r.Header.Set("Authorization", "Bearer "+bearer)
	r.Header.Set("Idempotency-Key", uuid.NewString())
	client := http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(r)
	if err != nil {
		return 0, "", "", err
	}
	defer func() { _ = response.Body.Close() }()
	var order struct{ ID, Status string }
	err = json.NewDecoder(response.Body).Decode(&order)
	return response.StatusCode, order.ID, order.Status, err
}

// load creates orders at a steady rate until stopped.
type load struct {
	since  time.Time
	bearer string
	stop   func()

	mu       sync.Mutex
	accepted []uuid.UUID
	failed   int
}

func startLoad(t *testing.T) *load {
	t.Helper()
	l := &load{since: time.Now(), bearer: token(t)}
	ctx, cancel := context.WithCancel(t.Context())
	var running sync.WaitGroup
	running.Go(func() {
		ticker := time.NewTicker(time.Second / rate)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// A request that hangs must not slow down the others, and one
				// that was sent is answered even if the load stops.
				running.Go(func() { l.create(context.WithoutCancel(ctx)) })
			}
		}
	})
	l.stop = func() { cancel(); running.Wait() }
	t.Cleanup(l.stop)
	return l
}

func (l *load) create(ctx context.Context) {
	code, id, _, err := call(ctx, http.MethodPost, "/orders", l.bearer, `{
		"restaurant_id": "burger-house",
		"items": [{"menu_item_id": "classic-burger", "quantity": 1}],
		"dropoff": {"address": "Rua Augusta, 100", "latitude": -23.55, "longitude": -46.66}
	}`)
	l.mu.Lock()
	defer l.mu.Unlock()
	parsed, parseErr := uuid.Parse(id)
	if err != nil || parseErr != nil || code != http.StatusAccepted {
		l.failed++
		return
	}
	l.accepted = append(l.accepted, parsed)
}

// counts returns how many orders were accepted and how many requests failed.
func (l *load) counts() (accepted, failed int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.accepted), l.failed
}

// waitAccepted waits for n more orders to be accepted and returns the last one.
func (l *load) waitAccepted(t *testing.T, n int) uuid.UUID {
	t.Helper()
	before, _ := l.counts()
	testenv.Eventually(t, time.Minute, func() error {
		if accepted, failed := l.counts(); accepted < before+n {
			return fmt.Errorf("%d orders accepted and %d requests failed", accepted, failed)
		}
		return nil
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.accepted[len(l.accepted)-1]
}

// database opens the database of a service as that service.
func database(t *testing.T, service string) *pgxpool.Pool {
	t.Helper()
	address := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(service, os.Getenv(strings.ToUpper(service)+"_DB_PASSWORD")),
		Host:   postgres, Path: service, RawQuery: "sslmode=disable",
	}
	return testenv.Pool(t, address.String())
}

// verify stops the load and waits for every invariant to hold. allNotices also
// asks for one arrival notice per delivered order, for the failures that do not
// interrupt the positions of the drivers.
func (l *load) verify(t *testing.T, allNotices bool) {
	t.Helper()
	// Some orders after the failure, to prove that the system takes them again.
	l.waitAccepted(t, 5)
	l.stop()
	l.check(t, allNotices)
}

// check is verify for a load that was already stopped.
func (l *load) check(t *testing.T, allNotices bool) {
	t.Helper()
	checker := invariants.New(database(t, "order"), database(t, "payment"), broker)
	started := time.Now()
	report, err := checker.Wait(t.Context(), invariants.Options{
		Since: l.since, Accepted: l.accepted, RequireNearby: allNotices,
	}, recovery)
	if err != nil {
		t.Fatalf("could not check: %v", err)
	}
	for i, violation := range report.Violations {
		if i == 20 {
			t.Errorf("and %d more violations", len(report.Violations)-i)
			break
		}
		t.Error(violation)
	}
	accepted, failed := l.counts()
	t.Logf("%d orders judged, %d accepted, %d requests failed, %d violations, checked %s after the load",
		report.Orders, accepted, failed, len(report.Violations), time.Since(started).Round(time.Second))
}
