package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/order/adapters/httpapi"
	"github.com/samuka7abr/larica/internal/order/adapters/memory"
	"github.com/samuka7abr/larica/internal/order/adapters/pg"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const body = `{
	"restaurant_id": "burger-house",
	"items": [{"menu_item_id": "classic-burger", "quantity": 2}, {"menu_item_id": "soda", "quantity": 1}],
	"dropoff": {"address": "Rua Augusta, 100", "latitude": -23.55, "longitude": -46.66}
}`

// restaurant is the menu in memory, which can be made to fail.
type restaurant struct {
	memory.Catalog
	failure error
	lookups int
}

func (r *restaurant) Lookup(ctx context.Context, id string, itemIDs []string) (domain.Restaurant, error) {
	r.lookups++
	if r.failure != nil {
		return domain.Restaurant{}, r.failure
	}
	return r.Catalog.Lookup(ctx, id, itemIDs)
}

type server struct {
	t       *testing.T
	handler http.Handler
	secret  string
	tokens  *auth.Tokens
	pool    *pgxpool.Pool
	menu    memory.Catalog
	remote  *restaurant
}

type response struct {
	status int
	header http.Header
	order  struct {
		ID         string
		Status     string
		TotalCents int64 `json:"total_cents"`
	}
	code string
}

func newServer(t *testing.T, options ...httpapi.Option) *server {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	secret := rand.Text() + rand.Text()
	tokens, err := auth.NewTokens(secret, auth.Customer, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	menu := memory.Default()
	remote := &restaurant{Catalog: menu}
	service := app.NewService(pg.NewStore(pool, uuid.New), remote, domain.Timeouts{Payment: time.Minute}, uuid.New, time.Now)
	return &server{t: t, handler: httpapi.New(service, tokens, options...), secret: secret, tokens: tokens, pool: pool, menu: menu, remote: remote}
}

func (s *server) do(customer, method, path, key, body string) response {
	s.t.Helper()
	request := httptest.NewRequestWithContext(s.t.Context(), method, path, strings.NewReader(body))
	if customer != "" {
		token, err := s.tokens.Issue(customer, time.Minute)
		if err != nil {
			s.t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	recorder := httptest.NewRecorder()
	s.handler.ServeHTTP(recorder, request)

	got := response{status: recorder.Code, header: recorder.Header()}
	var failure struct{ Error struct{ Code string } }
	if err := json.Unmarshal(recorder.Body.Bytes(), &got.order); err != nil {
		s.t.Fatalf("body %q: %v", recorder.Body, err)
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
		s.t.Fatal(err)
	}
	got.code = failure.Error.Code
	return got
}

func (s *server) create(customer, key, body string) response {
	s.t.Helper()
	return s.do(customer, http.MethodPost, "/orders", key, body)
}

func (s *server) mustCreate(customer, key, body string) response {
	s.t.Helper()
	got := s.create(customer, key, body)
	if got.status != http.StatusAccepted {
		s.t.Fatalf("got %d %s", got.status, got.code)
	}
	return got
}

func (s *server) orders() (n int) {
	s.t.Helper()
	if err := s.pool.QueryRow(s.t.Context(), "SELECT count(*) FROM orders").Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func TestCreationIsLimitedPerCustomer(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	// One more order every two seconds, after a burst of 30.
	s := newServer(t, httpapi.WithRateLimit(0.5, func() time.Time { return now }))

	for range 30 {
		s.mustCreate("alice", "k", body)
	}
	got := s.create("alice", "other", body)
	if got.status != http.StatusTooManyRequests || got.code != "rate_limited" || got.header.Get("Retry-After") != "2" {
		t.Fatalf("got %d %s, Retry-After %q", got.status, got.code, got.header.Get("Retry-After"))
	}
	if n := s.orders(); n != 1 {
		t.Errorf("%d orders, want only the one of the burst", n)
	}
	s.mustCreate("bob", "k", body)

	now = now.Add(2 * time.Second)
	s.mustCreate("alice", "other", body)
	if got := s.create("alice", "third", body); got.status != http.StatusTooManyRequests {
		t.Errorf("got %d %s, want only one more", got.status, got.code)
	}
}

func TestCreateGetAndCancel(t *testing.T) {
	s := newServer(t)
	created := s.mustCreate("alice", "k", body)
	path := "/orders/" + created.order.ID
	if created.order.Status != "pending_payment" || created.order.TotalCents != 5880 || created.header.Get("Location") != path {
		t.Fatalf("got %+v", created)
	}
	if got := s.do("alice", http.MethodGet, path, "", ""); got.status != http.StatusOK || got.order != created.order {
		t.Fatalf("got %+v", got)
	}
	if got := s.do("alice", http.MethodPost, path+"/cancel", "", ""); got.status != http.StatusOK || got.order.Status != "cancelled" {
		t.Fatalf("got %+v", got)
	}
	if got := s.do("alice", http.MethodPost, path+"/cancel", "", ""); got.status != http.StatusConflict {
		t.Fatalf("cancelled twice: %+v", got)
	}
}

func TestSameKeyAndBodyReturnTheSameOrder(t *testing.T) {
	s := newServer(t)
	first := s.mustCreate("alice", "k", body)

	// The answer cannot depend on the menu of today or on the JSON formatting.
	s.menu["burger-house"].Items["soda"] = domain.MenuItem{Name: "Soda", PriceCents: 9900}
	second := s.mustCreate("alice", "k", strings.Join(strings.Fields(body), " "))
	if second.order != first.order || s.orders() != 1 {
		t.Fatalf("got %+v, want %+v", second.order, first.order)
	}
}

func TestSameKeyWithAnotherBodyIsAConflict(t *testing.T) {
	s := newServer(t)
	s.mustCreate("alice", "k", body)
	got := s.create("alice", "k", strings.Replace(body, `"quantity": 2`, `"quantity": 3`, 1))
	if got.status != http.StatusConflict || got.code != "idempotency_key_reused" || s.orders() != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestCustomersDoNotShareKeys(t *testing.T) {
	s := newServer(t)
	alice, bob := s.mustCreate("alice", "k", body), s.mustCreate("bob", "k", body)
	if alice.order.ID == bob.order.ID {
		t.Fatal("bob received the order of alice")
	}
}

func TestPriceFromTheClientIsIgnored(t *testing.T) {
	s := newServer(t)
	cheap := strings.Replace(body, `"quantity": 2`, `"quantity": 2, "price": 1, "unit_price_cents": 1`, 1)
	cheap = strings.Replace(cheap, `{`, `{"total_cents": 1,`, 1)
	if got := s.mustCreate("alice", "k", cheap); got.order.TotalCents != 5880 {
		t.Fatalf("got total %d", got.order.TotalCents)
	}
}

func TestOrderOfAnotherCustomer(t *testing.T) {
	s := newServer(t)
	path := "/orders/" + s.mustCreate("alice", "k", body).order.ID
	if got := s.do("bob", http.MethodGet, path, "", ""); got.status != http.StatusNotFound {
		t.Errorf("bob reads it: %+v", got)
	}
	if got := s.do("bob", http.MethodPost, path+"/cancel", "", ""); got.status != http.StatusNotFound {
		t.Errorf("bob cancels it: %+v", got)
	}
	if got := s.do("alice", http.MethodGet, path, "", ""); got.order.Status != "pending_payment" {
		t.Errorf("got %+v", got)
	}
}

func TestDriverIsNotACustomer(t *testing.T) {
	s := newServer(t)
	id := s.do("alice", "POST", "/orders", "k", body).order.ID
	drivers, err := auth.NewTokens(s.secret, auth.Driver, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	s.tokens = drivers
	if got := s.do("alice", "GET", "/orders/"+id, "", ""); got.status != 401 {
		t.Errorf("got %d, want 401", got.status)
	}
}

func TestRefusedRequests(t *testing.T) {
	s := newServer(t)
	replace := func(from, to string) string { return strings.Replace(body, from, to, 1) }
	tests := map[string]struct {
		customer, key, body string
		status              int
		code                string
	}{
		"no token":           {"", "k", body, 401, "unauthorized"},
		"no key":             {"alice", "", body, 400, "invalid_idempotency_key"},
		"long key":           {"alice", strings.Repeat("k", 256), body, 400, "invalid_idempotency_key"},
		"not JSON":           {"alice", "k", "{", 400, "invalid_json"},
		"huge body":          {"alice", "k", `{"x":"` + strings.Repeat("a", 65<<10) + `"}`, 400, "invalid_json"},
		"no location":        {"alice", "k", replace(`, "longitude": -46.66`, ""), 422, "invalid_order"},
		"zero quantity":      {"alice", "k", replace(`"quantity": 2`, `"quantity": 0`), 422, "invalid_order"},
		"unknown restaurant": {"alice", "k", replace("burger-house", "nowhere"), 422, "not_on_the_menu"},
		"unavailable item":   {"alice", "k", replace("classic-burger", "milkshake"), 422, "not_on_the_menu"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := s.create(tt.customer, tt.key, tt.body)
			if got.status != tt.status || got.code != tt.code {
				t.Fatalf("got %d %s, want %d %s", got.status, got.code, tt.status, tt.code)
			}
		})
	}
	if got := s.do("alice", http.MethodGet, "/orders/not-a-uuid", "", ""); got.status != http.StatusNotFound {
		t.Errorf("got %+v", got)
	}
	if n := s.orders(); n != 0 {
		t.Errorf("%d orders were created", n)
	}
}

func TestUnavailableMenuRecordsNothing(t *testing.T) {
	s := newServer(t)
	s.remote.failure = fmt.Errorf("%w: connection refused", domain.ErrMenuUnavailable)

	got := s.create("alice", "k", body)
	if got.status != http.StatusServiceUnavailable || got.code != "menu_unavailable" || got.header.Get("Retry-After") != "5" {
		t.Fatalf("got %d %s, Retry-After %q", got.status, got.code, got.header.Get("Retry-After"))
	}
	if n := s.orders(); n != 0 {
		t.Fatalf("%d orders", n)
	}

	s.remote.failure = nil
	created := s.mustCreate("alice", "k", body)

	// An order that exists is answered without the restaurant.
	s.remote.failure = domain.ErrMenuUnavailable
	lookups := s.remote.lookups
	if repeated := s.mustCreate("alice", "k", body); repeated.order != created.order || s.remote.lookups != lookups {
		t.Fatalf("got %+v after %d lookups", repeated.order, s.remote.lookups-lookups)
	}
}

// Postgres refuses these, which used to surface as an internal error.
func TestTextThatCannotBeStored(t *testing.T) {
	s := newServer(t)
	nul := strings.Replace(body, "Rua Augusta, 100", `Rua \u0000`, 1)
	if got := s.create("alice", "k", nul); got.status != http.StatusUnprocessableEntity || got.code != "invalid_order" {
		t.Errorf("a NUL in the address: %d %s", got.status, got.code)
	}
	if got := s.create("alice", "k\xff", body); got.status != http.StatusBadRequest || got.code != "invalid_idempotency_key" {
		t.Errorf("a key that is not UTF-8: %d %s", got.status, got.code)
	}
	if s.orders() != 0 {
		t.Error("an order was stored")
	}
}
