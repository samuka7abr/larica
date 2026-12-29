//go:build e2e

// What the death of a service, or a second instance of one, must not break.
package e2e_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// A service that dies in the middle of the saga leaves no order behind, and
// charges none twice.
func TestNoOrderIsStuckAfterAServiceIsKilled(t *testing.T) {
	// Each charge takes a while, so that there are orders at every step.
	const slow = "PAYMENT_LATENCY=1s"
	for _, service := range []string{"payment", "order"} {
		t.Run(service, func(t *testing.T) {
			configure(t, "payment", slow)
			ids := createOrders(t, 20)
			// Payments of different partitions finish in any order, so no
			// order in particular is paid first or left for last.
			waiting := 0
			testenv.Eventually(t, patience, func() error {
				waiting = 0
				for _, id := range ids {
					if _, status := request(t, http.MethodGet, "/orders/"+id, ""); status == "pending_payment" {
						waiting++
					}
				}
				if waiting == len(ids) {
					return fmt.Errorf("none of the %d orders is paid yet", len(ids))
				}
				return nil
			})
			if waiting < len(ids)/2 {
				t.Fatalf("only %d of %d orders wait for payment, so this is not the middle of the saga", waiting, len(ids))
			}
			t.Cleanup(func() { composeUp(t, service) })
			compose(t, nil, "kill", "--signal", "SIGKILL", service)
			composeUp(t, service, slow)

			statuses := waitFinal(t, 5*time.Minute, ids)
			charges, _ := money(t, ids)
			for _, id := range ids {
				if charges[id] != 1 {
					t.Errorf("order %s has %d charges", id, charges[id])
				}
			}
			t.Logf("orders by status: %v", statuses)
		})
	}
}

// Two instances of Delivery share the drivers and the events, and two of the
// gateway each read everything, so an order is followed whichever answers.
func TestOrdersAreTrackedWithTwoInstances(t *testing.T) {
	const second = "http://localhost:8083" // see compose.replicas.yaml
	files := []string{"-f", "compose.yaml", "-f", "test/e2e/compose.replicas.yaml"}
	up := []string{"up", "--detach", "--no-build", "--no-deps", "--wait"}
	t.Cleanup(func() {
		compose(t, nil, append(files, "rm", "--stop", "--force", "realtime-2")...)
		compose(t, nil, append(up, "--scale", "delivery=1", "delivery")...)
	})
	compose(t, nil, append(append(files, up...), "--scale", "delivery=2", "delivery", "realtime-2")...)

	ids := createOrders(t, 6)
	token := customerToken(t, 3*patience)
	ctx, cancel := context.WithTimeout(t.Context(), 3*patience)
	defer cancel()
	type result struct {
		id, gateway, stream string
		err                 error
	}
	results := make(chan result, len(ids))
	for i, id := range ids {
		address := gateway
		if i%2 == 1 {
			address = second
		}
		go func() {
			stream, err := readStream(ctx, address+"/tracking/orders/"+id, token)
			results <- result{id, address, stream, err}
		}()
	}
	for range ids {
		r := <-results
		if r.err != nil {
			t.Errorf("order %s on %s: %v", r.id, r.gateway, r.err)
			continue
		}
		for _, want := range []string{"event: location\n", "id: delivered\n"} {
			if !strings.Contains(r.stream, want) {
				t.Errorf("order %s on %s: no %q in the stream:\n%s", r.id, r.gateway, want, r.stream)
			}
		}
	}
}

// readStream reads the events of an order until the gateway ends them, asking
// again while it does not know the order yet.
func readStream(ctx context.Context, address, token string) (string, error) {
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return "", err
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return "", err
		}
		if response.StatusCode == http.StatusOK {
			stream, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			return string(stream), err
		}
		_ = response.Body.Close()
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return "", fmt.Errorf("%w, last answer %s", ctx.Err(), response.Status)
		}
	}
}
