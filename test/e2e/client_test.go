//go:build e2e || kind

// Package e2e_test drives the whole system from the outside, breaking it on
// purpose. Run it on Docker Compose with "make e2e" and on Kubernetes with
// "make kind-e2e".
package e2e_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const (
	api      = "http://localhost:8080"
	customer = "e2e"
	patience = 60 * time.Second
)

// customerToken signs a token of the customer of the tests.
func customerToken(t *testing.T, ttl time.Duration) string {
	t.Helper()
	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"), auth.Customer, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(customer, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func request(t *testing.T, method, path, body string) (id, status string) {
	t.Helper()
	token := customerToken(t, time.Minute)
	r, err := http.NewRequestWithContext(t.Context(), method, api+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Idempotency-Key", uuid.NewString())
	var response *http.Response
	var reply []byte
	send := func() (err error) {
		response, err = http.DefaultClient.Do(r)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		reply, err = io.ReadAll(response.Body)
		return err
	}
	// A read is safe to repeat, and a connection to a pod that was deleted can
	// be reset for a moment after another one took its place.
	if method == http.MethodGet {
		testenv.Eventually(t, patience, send)
	} else if err := send(); err != nil {
		t.Fatal(err)
	}
	var order struct{ ID, Status string }
	if err := json.Unmarshal(reply, &order); err != nil || response.StatusCode >= http.StatusBadRequest {
		t.Fatalf("%s %s: %s, %v", method, path, response.Status, err)
	}
	return order.ID, order.Status
}

func createOrders(t *testing.T, n int) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i], _ = request(t, http.MethodPost, "/orders", `{
			"restaurant_id": "burger-house",
			"items": [{"menu_item_id": "classic-burger", "quantity": 1}],
			"dropoff": {"address": "Rua Augusta, 100", "latitude": -23.55, "longitude": -46.66}
		}`)
	}
	return ids
}

// waitFinal returns how many orders ended in each status.
func waitFinal(t *testing.T, timeout time.Duration, ids []string) map[string]int {
	t.Helper()
	var statuses map[string]int
	testenv.Eventually(t, timeout, func() error {
		statuses = map[string]int{}
		for _, id := range ids {
			_, status := request(t, http.MethodGet, "/orders/"+id, "")
			statuses[status]++
		}
		if statuses["delivered"]+statuses["cancelled"] != len(ids) {
			return fmt.Errorf("orders by status: %v", statuses)
		}
		return nil
	})
	return statuses
}
