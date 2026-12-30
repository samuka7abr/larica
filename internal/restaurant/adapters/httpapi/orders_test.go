package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

const orders = "/restaurants/" + owner + "/orders"

// ask records an order of the restaurant, as the consumer would.
func (s *server) ask(left time.Duration) string {
	s.t.Helper()
	approval := domain.Approval{
		OrderID: uuid.New(), RestaurantID: owner, ExpiresAt: time.Now().Add(left), State: domain.Pending,
		Items: []domain.ApprovalItem{{MenuItemID: "classic-burger", Name: "Burger", Quantity: 2, UnitPriceCents: 100}},
	}
	err := pgx.BeginFunc(s.t.Context(), s.pool, func(tx pgx.Tx) error {
		return s.approvals.Requested(s.t.Context(), pg.In(tx), approval)
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return approval.OrderID.String()
}

// listed returns the orders as the restaurant receives them.
func (s *server) listed(path string) []map[string]any {
	s.t.Helper()
	request := httptest.NewRequestWithContext(s.t.Context(), http.MethodGet, path, nil)
	request.Header.Set("Authorization", "Bearer "+s.token(owner, auth.Restaurant))
	recorder := httptest.NewRecorder()
	s.handler.ServeHTTP(recorder, request)
	var body struct{ Orders []map[string]any }
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusOK {
		s.t.Fatalf("got %d, %v: %s", recorder.Code, err, recorder.Body)
	}
	return body.Orders
}

// post answers an order as its restaurant.
func (s *server) post(orderID, action, body string) (int, string) {
	s.t.Helper()
	got := s.send(s.token(owner, auth.Restaurant), http.MethodPost, orders+"/"+orderID+"/"+action, body)
	return got.status, got.body.Error.Code
}

func TestListsWhatWaitsForAnAnswer(t *testing.T) {
	s := newServer(t)
	orderID := s.ask(time.Minute)
	s.ask(-time.Second)

	got := s.listed(orders + "?status=pending")
	if len(got) != 1 || got[0]["order_id"] != orderID || got[0]["total_cents"] != 200.0 || got[0]["expires_at"] == "" {
		t.Fatalf("got %+v", got)
	}
	// Nothing else is sent, so nothing of the customer can be.
	var fields []string
	for field := range got[0] {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	if want := []string{"expires_at", "items", "order_id", "total_cents"}; !slices.Equal(fields, want) {
		t.Errorf("got fields %v", fields)
	}
	if len(s.listed(orders)) != 1 {
		t.Error("the default status is pending")
	}
	if status := s.send(s.token(owner, auth.Restaurant), http.MethodGet, orders+"?status=accepted", "").status; status != 422 {
		t.Errorf("got %d", status)
	}
}

func TestAnswers(t *testing.T) {
	s := newServer(t)
	accepted, rejected, cancelled, late := s.ask(time.Minute), s.ask(time.Minute), s.ask(time.Minute), s.ask(-time.Second)
	err := pgx.BeginFunc(t.Context(), s.pool, func(tx pgx.Tx) error {
		return s.approvals.Cancelled(t.Context(), pg.In(tx), uuid.MustParse(cancelled))
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		order, action, body string
		status              int
		code                string
	}{
		{accepted, "accept", "", 200, ""},
		{accepted, "accept", "", 200, ""},
		{accepted, "reject", `{"reason":"closed"}`, 409, "already_answered"},
		{rejected, "reject", `{"reason":"nope"}`, 422, "invalid_answer"},
		{rejected, "reject", `{}`, 422, "invalid_answer"},
		{rejected, "reject", `no`, 400, "invalid_json"},
		{rejected, "reject", `{"reason":"closed"}`, 200, ""},
		{rejected, "accept", "", 409, "already_answered"},
		{cancelled, "accept", "", 409, "cancelled"},
		{late, "accept", "", 409, "expired"},
		{uuid.NewString(), "accept", "", 404, "not_found"},
		{"not-a-uuid", "accept", "", 404, "not_found"},
	} {
		if status, code := s.post(c.order, c.action, c.body); status != c.status || code != c.code {
			t.Errorf("%s %s %s: got %d %q", c.order, c.action, c.body, status, code)
		}
	}
}

func TestAcceptingWhatRanOutIsAConflict(t *testing.T) {
	s := newServer(t)
	orderID := s.ask(time.Minute)
	gone := domain.Item{ID: "classic-burger", Name: "Burger", PriceCents: 100}
	if err := s.catalog.SaveItem(t.Context(), owner, gone); err != nil {
		t.Fatal(err)
	}
	if status, code := s.post(orderID, "accept", ""); status != 409 || code != "item_unavailable" {
		t.Fatalf("got %d %q", status, code)
	}
}

func TestOtherRestaurantsSeeNothing(t *testing.T) {
	s := newServer(t)
	orderID := s.ask(time.Minute)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, orders},
		{http.MethodPost, orders + "/" + orderID + "/accept"},
		// Its own path, with the order of another.
		{http.MethodPost, "/restaurants/pizza-place/orders/" + orderID + "/accept"},
	} {
		if status := s.send(s.token("pizza-place", auth.Restaurant), c.method, c.path, "").status; status != 404 {
			t.Errorf("%s %s: got %d", c.method, c.path, status)
		}
		for _, token := range []string{"", s.token(owner, auth.Customer)} {
			if status := s.send(token, c.method, c.path, "").status; status != 401 {
				t.Errorf("%s %s without a restaurant token: got %d", c.method, c.path, status)
			}
		}
	}
	if len(s.listed(orders)) != 1 {
		t.Error("the order was answered")
	}
}
