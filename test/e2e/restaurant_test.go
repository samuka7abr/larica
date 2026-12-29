//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const restaurantAPI = "http://localhost:8081"

// asRestaurant calls the API of Restaurant as the burger house, and decodes the
// answer into v.
func asRestaurant(t *testing.T, method, path string, v any) error {
	t.Helper()
	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"), auth.Restaurant, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue("burger-house", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), method, restaurantAPI+"/restaurants/burger-house"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %s", method, path, response.Status)
	}
	return json.NewDecoder(response.Body).Decode(v)
}

// postOrder asks for an order and returns the status of the answer and the ID.
func postOrder(t *testing.T) (code int, id string) {
	t.Helper()
	return orderItem(t, "classic-burger")
}

// orderItem asks for one of an item of the burger house.
func orderItem(t *testing.T, item string) (code int, id string) {
	t.Helper()
	// Also used to put the system back, after the context of the test ended.
	r, err := http.NewRequestWithContext(context.WithoutCancel(t.Context()), http.MethodPost, api+"/orders", strings.NewReader(`{
		"restaurant_id": "burger-house",
		"items": [{"menu_item_id": "`+item+`", "quantity": 1}],
		"dropoff": {"address": "Rua Augusta, 100", "latitude": -23.55, "longitude": -46.66}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+customerToken(t, time.Minute))
	r.Header.Set("Idempotency-Key", uuid.NewString())
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	var order struct{ ID string }
	if err := json.NewDecoder(response.Body).Decode(&order); err != nil {
		t.Fatalf("%s: %v", response.Status, err)
	}
	return response.StatusCode, order.ID
}

// With Restaurant down no order is created, and those waiting are not lost.
func TestRestaurantDown(t *testing.T) {
	configure(t, "restaurant", "RESTAURANT_AUTO_ANSWER=false")
	waiting := createOrders(t, 1)[0]
	testenv.Eventually(t, patience, func() error {
		if _, status := request(t, http.MethodGet, "/orders/"+waiting, ""); status != "awaiting_restaurant" {
			return fmt.Errorf("order is %s", status)
		}
		return nil
	})
	stopService(t, "restaurant")
	if code, _ := postOrder(t); code != http.StatusServiceUnavailable {
		t.Errorf("got %d with Restaurant down, want 503", code)
	}

	// Back with the automatic answer, as by default.
	startService(t, "restaurant")
	var next string
	testenv.Eventually(t, patience, func() error {
		code, id := postOrder(t)
		if code != http.StatusAccepted {
			return fmt.Errorf("got %d", code)
		}
		next = id
		return nil
	})
	if got := waitFinal(t, patience, []string{waiting, next}); got["delivered"] != 2 {
		t.Fatalf("got %v", got)
	}
}

// Without the automatic answer, an order waits until the restaurant accepts it.
func TestOrderWaitsForTheRestaurantToAccept(t *testing.T) {
	configure(t, "restaurant", "RESTAURANT_AUTO_ANSWER=false")
	id := createOrders(t, 1)[0]

	testenv.Eventually(t, patience, func() error {
		var pending struct {
			Orders []struct {
				OrderID string `json:"order_id"`
			} `json:"orders"`
		}
		if err := asRestaurant(t, http.MethodGet, "/orders?status=pending", &pending); err != nil {
			return err
		}
		ids := make([]string, len(pending.Orders))
		for i, order := range pending.Orders {
			ids[i] = order.OrderID
		}
		if !slices.Contains(ids, id) {
			return fmt.Errorf("order %s is not among the pending ones %v", id, ids)
		}
		return nil
	})
	if _, status := request(t, http.MethodGet, "/orders/"+id, ""); status != "awaiting_restaurant" {
		t.Fatalf("order is %s before anyone answered", status)
	}

	var answer map[string]any
	if err := asRestaurant(t, http.MethodPost, "/orders/"+id+"/accept", &answer); err != nil {
		t.Fatal(err)
	}
	if got := waitFinal(t, patience, []string{id}); got["delivered"] != 1 {
		t.Fatalf("got %v", got)
	}
}
