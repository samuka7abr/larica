//go:build e2e

// The criterion of M5: the main flow, with every service real.
package e2e_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// firstAvailableItem reads the public menus, as a customer does before asking.
func firstAvailableItem(t *testing.T) (restaurantID, itemID string, price int64) {
	t.Helper()
	read := func(path string, v any) {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, restaurantAPI+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		if err := json.NewDecoder(response.Body).Decode(v); err != nil {
			t.Fatalf("GET %s: %s, %v", path, response.Status, err)
		}
	}
	var list struct{ Restaurants []struct{ ID string } }
	read("/restaurants", &list)
	if len(list.Restaurants) == 0 {
		t.Fatal("there is no restaurant")
	}
	var menu struct {
		Items []struct {
			ID         string
			PriceCents int64 `json:"price_cents"`
			Available  bool
		}
	}
	read("/restaurants/"+list.Restaurants[0].ID+"/menu", &menu)
	for _, item := range menu.Items {
		if item.Available {
			return list.Restaurants[0].ID, item.ID, item.PriceCents
		}
	}
	t.Fatal("there is nothing to order")
	return "", "", 0
}

func TestOrderFromTheMenuIsDeliveredAndNotified(t *testing.T) {
	restaurantID, itemID, price := firstAvailableItem(t)
	body := fmt.Sprintf(`{"restaurant_id": %q, "items": [{"menu_item_id": %q, "quantity": 2}],
		"dropoff": {"address": "Rua Augusta, 100", "latitude": -23.55, "longitude": -46.66}}`, restaurantID, itemID)
	id, _ := request(t, http.MethodPost, "/orders", body)
	if got := waitFinal(t, patience, []string{id}); got["delivered"] != 1 {
		t.Fatalf("got %v", got)
	}

	var total int64
	err := serviceDatabase(t, "order").QueryRow(t.Context(), "SELECT total_cents FROM orders WHERE id::text = $1", id).Scan(&total)
	if err != nil || total != 2*price {
		t.Errorf("total %d, want twice the price of the menu %d, %v", total, price, err)
	}
	waitNotices(t, notificationDatabase(t), []string{id})
}

// answer gives the answer of the restaurant and returns the status and the body.
func answer(t *testing.T, orderID string) (int, string) {
	t.Helper()
	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"), auth.Restaurant, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue("burger-house", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		restaurantAPI+"/restaurants/burger-house/orders/"+url.PathEscape(orderID)+"/accept", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	reply, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(reply)
}

func pendingOrders(t *testing.T) ([]string, error) {
	t.Helper()
	var pending struct {
		Orders []struct {
			OrderID string `json:"order_id"`
		}
	}
	if err := asRestaurant(t, http.MethodGet, "/orders?status=pending", &pending); err != nil {
		return nil, err
	}
	ids := make([]string, len(pending.Orders))
	for i, order := range pending.Orders {
		ids[i] = order.OrderID
	}
	return ids, nil
}

// waitPending waits until the order is, or is no longer, waiting for an answer.
func waitPending(t *testing.T, id string, want bool) {
	t.Helper()
	testenv.Eventually(t, patience, func() error {
		ids, err := pendingOrders(t)
		if err != nil {
			return err
		}
		if slices.Contains(ids, id) != want {
			return fmt.Errorf("order %s among the pending ones: %t", id, !want)
		}
		return nil
	})
}

func TestCancellingBeforeTheRestaurantAccepts(t *testing.T) {
	configure(t, "restaurant", "RESTAURANT_AUTO_ANSWER=false")
	id := createOrders(t, 1)[0]
	waitPending(t, id, true)

	request(t, http.MethodPost, "/orders/"+id+"/cancel", "")
	if got := waitFinal(t, patience, []string{id}); got["cancelled"] != 1 {
		t.Fatalf("got %v", got)
	}
	if charges, refunds := money(t, []string{id}); charges[id] != 1 || refunds[id] != 1 {
		t.Errorf("%d charges and %d refunds, want one of each", charges[id], refunds[id])
	}

	// The restaurant learns of it from an event of its own.
	waitPending(t, id, false)
	if code, body := answer(t, id); code != http.StatusConflict || !strings.Contains(body, `"cancelled"`) {
		t.Errorf("accepting a cancelled order got %d %s", code, body)
	}

	db := notificationDatabase(t)
	testenv.Eventually(t, patience, func() error {
		var state string
		err := db.QueryRow(t.Context(),
			"SELECT state FROM notifications WHERE order_id::text = $1 AND kind = 'cancelled'", id).Scan(&state)
		if err != nil || state != "sent" {
			return fmt.Errorf("notice of the cancellation is %q, %w", state, err)
		}
		return nil
	})
}

func TestDuplicatedEventsRepeatNoNoticeAndNoAnswer(t *testing.T) {
	duplicated := duplicateEvents(t)
	ids := createOrders(t, 5)
	if got := waitFinal(t, patience, ids); got["delivered"] != len(ids) {
		t.Fatalf("got %v", got)
	}
	sent := waitNotices(t, notificationDatabase(t), ids)
	waitIdle(t)
	if n := duplicated(); n < 2*len(ids) {
		t.Fatalf("only %d events were duplicated", n)
	}

	for _, notice := range sent {
		testenv.Eventually(t, patience, func() error {
			if n := deliveries(t)[notice]; n != 1 {
				return fmt.Errorf("%s was delivered %d times", notice, n)
			}
			return nil
		})
	}
	// An answer is an event in the outbox of Restaurant.
	rows, err := serviceDatabase(t, "restaurant").Query(t.Context(),
		"SELECT key, count(*) FROM outbox WHERE key = ANY($1) GROUP BY key", ids)
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]int{}
	var key string
	var count int
	if _, err := pgx.ForEachRow(rows, []any{&key, &count}, func() error { answers[key] = count; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if answers[id] != 1 {
			t.Errorf("order %s was answered %d times", id, answers[id])
		}
	}
	assertNoDeadLetters(t)
}

// serviceDatabase connects as a service to its own database.
func serviceDatabase(t *testing.T, service string) *pgxpool.Pool {
	t.Helper()
	address := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(service, os.Getenv(strings.ToUpper(service)+"_DB_PASSWORD")),
		Host:   "localhost:5432", Path: service, RawQuery: "sslmode=disable",
	}
	return testenv.Pool(t, address.String())
}
