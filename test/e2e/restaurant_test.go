//go:build e2e

package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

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
