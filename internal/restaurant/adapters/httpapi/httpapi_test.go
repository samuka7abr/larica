package httpapi_test

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/events"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/httpapi"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
	"github.com/samuka7abr/larica/internal/restaurant/app"
)

const (
	owner = "burger-house"
	place = `{"name": "Burger House 2", "latitude": -23.5, "longitude": -46.6}`
	item  = `{"name": "Onion rings", "price_cents": 1500, "available": true}`
)

type server struct {
	t       *testing.T
	handler http.Handler
	secret  string
	tokens  *auth.Tokens

	pool      *pgxpool.Pool
	catalog   *app.Menu
	approvals *app.Approvals
}

type response struct {
	status int
	header http.Header
	body   struct {
		ID, Name            string
		Latitude, Longitude float64
		Restaurants         []struct{ ID, Name string }
		Items               []menuItem
		Error               struct{ Code, Message string }
	}
}

type menuItem struct {
	ID         string
	Name       string
	PriceCents int64 `json:"price_cents"`
	Available  bool
}

func newServer(t *testing.T) *server {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	secret := rand.Text() + rand.Text()
	tokens, err := auth.NewTokens(secret, auth.Restaurant, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	menu := app.NewMenu(pg.NewStore(pool))
	approvals := app.NewApprovals(pool, pg.NewStore(pool), events.Encode, uuid.New, time.Now)
	return &server{
		t: t, handler: httpapi.New(menu, approvals, tokens), secret: secret, tokens: tokens,
		pool: pool, catalog: menu, approvals: approvals,
	}
}

// token is for the given audience, signed with the secret of the server.
func (s *server) token(subject string, audience auth.Audience) string {
	s.t.Helper()
	tokens, err := auth.NewTokens(s.secret, audience, time.Now)
	if err != nil {
		s.t.Fatal(err)
	}
	token, err := tokens.Issue(subject, time.Minute)
	if err != nil {
		s.t.Fatal(err)
	}
	return token
}

func (s *server) send(token, method, path, body string) response {
	s.t.Helper()
	request := httptest.NewRequestWithContext(s.t.Context(), method, path, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	s.handler.ServeHTTP(recorder, request)

	got := response{status: recorder.Code, header: recorder.Header()}
	if recorder.Body.Len() > 0 && strings.HasPrefix(got.header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(recorder.Body.Bytes(), &got.body); err != nil {
			s.t.Fatalf("body %q: %v", recorder.Body, err)
		}
	}
	return got
}

// put sends a change as the owner of burger-house.
func (s *server) put(path, body string) response {
	s.t.Helper()
	return s.send(s.token(owner, auth.Restaurant), http.MethodPut, path, body)
}

func (s *server) menu(id string) response {
	s.t.Helper()
	return s.send("", http.MethodGet, "/restaurants/"+id+"/menu", "")
}

func (s *server) item(restaurantID, itemID string) (menuItem, bool) {
	s.t.Helper()
	for _, found := range s.menu(restaurantID).body.Items {
		if found.ID == itemID {
			return found, true
		}
	}
	return menuItem{}, false
}

func TestChangesShowUpInTheNextRead(t *testing.T) {
	s := newServer(t)
	path := "/restaurants/burger-house/items/onion-rings"

	if got := s.put(path, item); got.status != http.StatusOK || got.body.ID != "onion-rings" {
		t.Fatalf("got %d %+v", got.status, got.body)
	}
	want := menuItem{ID: "onion-rings", Name: "Onion rings", PriceCents: 1500, Available: true}
	if got, _ := s.item(owner, "onion-rings"); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	s.put(path, `{"name": "Onion rings", "price_cents": 1700, "available": false}`)
	want.PriceCents, want.Available = 1700, false
	if got, _ := s.item(owner, "onion-rings"); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	if got := s.put("/restaurants/burger-house", place); got.status != http.StatusOK || got.body.Name != "Burger House 2" {
		t.Fatalf("got %d %+v", got.status, got.body)
	}
	got := s.menu(owner).body
	if got.Name != "Burger House 2" || got.Latitude != -23.5 || got.Longitude != -46.6 {
		t.Fatalf("got %+v", got)
	}
}

func TestAnyoneListsRestaurantsAndRegisteringAddsOne(t *testing.T) {
	s := newServer(t)
	token := s.token("taco-bar", auth.Restaurant)
	if got := s.send(token, http.MethodPut, "/restaurants/taco-bar", `{"name": "Taco Bar", "latitude": 0, "longitude": 0}`); got.status != http.StatusOK {
		t.Fatalf("got %d %+v", got.status, got.body)
	}
	got := s.send("", http.MethodGet, "/restaurants", "")
	if got.status != http.StatusOK || len(got.body.Restaurants) != 3 || got.body.Restaurants[2].ID != "taco-bar" {
		t.Fatalf("got %d %+v", got.status, got.body)
	}
	if menu := s.menu("taco-bar"); menu.status != http.StatusOK || menu.body.Items == nil || len(menu.body.Items) != 0 {
		t.Fatalf("got %d %+v", menu.status, menu.body)
	}
}

func TestOnlyTheRestaurantChangesItself(t *testing.T) {
	s := newServer(t)
	before := s.menu(owner).body
	tests := []struct {
		name, token string
		status      int
	}{
		{"no token", "", http.StatusUnauthorized},
		{"customer token", s.token(owner, auth.Customer), http.StatusUnauthorized},
		{"driver token", s.token(owner, auth.Driver), http.StatusUnauthorized},
		{"service token", s.token(owner, auth.Service), http.StatusUnauthorized},
		{"another restaurant", s.token("pizza-place", auth.Restaurant), http.StatusNotFound},
	}
	for _, test := range tests {
		for path, body := range map[string]string{
			"/restaurants/burger-house":                      place,
			"/restaurants/burger-house/items/classic-burger": item,
		} {
			got := s.send(test.token, http.MethodPut, path, body)
			if got.status != test.status {
				t.Errorf("%s on %s: got %d, want %d", test.name, path, got.status, test.status)
			}
			if test.status == http.StatusUnauthorized && got.header.Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s on %s: no challenge", test.name, path)
			}
		}
	}
	after := s.menu(owner).body
	if after.Name != before.Name || len(after.Items) != len(before.Items) {
		t.Fatalf("menu changed: %+v", after)
	}
}

func TestInvalidChangesAreRefused(t *testing.T) {
	s := newServer(t)
	before := s.menu(owner).body
	rings := "/restaurants/burger-house/items/onion-rings"
	self := "/restaurants/burger-house"
	tests := []struct {
		name, path, body string
		status           int
	}{
		{"zero price", rings, `{"name": "a", "price_cents": 0, "available": true}`, 422},
		{"negative price", rings, `{"name": "a", "price_cents": -1, "available": true}`, 422},
		{"price above the limit", rings, `{"name": "a", "price_cents": 10000001, "available": true}`, 422},
		{"fractional price", rings, `{"name": "a", "price_cents": 10.5, "available": true}`, 400},
		{"no price", rings, `{"name": "a", "available": true}`, 422},
		{"no availability", rings, `{"name": "a", "price_cents": 100}`, 422},
		{"no item name", rings, `{"price_cents": 100, "available": true}`, 422},
		{"item ID", "/restaurants/burger-house/items/Onion_Rings", item, 422},
		{"latitude out of range", self, `{"name": "a", "latitude": 91, "longitude": 0}`, 422},
		{"longitude out of range", self, `{"name": "a", "latitude": 0, "longitude": -181}`, 422},
		{"no latitude", self, `{"name": "a", "longitude": 0}`, 422},
		{"not a number", self, `{"name": "a", "latitude": "north", "longitude": 0}`, 400},
		{"not JSON", self, `name=a`, 400},
		{"too large", self, `{"name": "` + strings.Repeat("a", 70<<10) + `"}`, 400},
	}
	for _, test := range tests {
		got := s.put(test.path, test.body)
		if got.status != test.status || got.body.Error.Code == "" {
			t.Errorf("%s: got %d %+v, want %d", test.name, got.status, got.body.Error, test.status)
		}
	}
	got := s.send(s.token("Bad_ID", auth.Restaurant), http.MethodPut, "/restaurants/Bad_ID", place)
	if got.status != http.StatusUnprocessableEntity {
		t.Errorf("restaurant ID: got %d", got.status)
	}
	after := s.menu(owner).body
	if after.Name != before.Name || len(after.Items) != len(before.Items) {
		t.Fatalf("menu changed: %+v", after)
	}
}

func TestUnknownRestaurantIsNotFound(t *testing.T) {
	s := newServer(t)
	for _, id := range []string{"taco-bar", "Bad_ID"} {
		if got := s.menu(id); got.status != http.StatusNotFound || got.body.Error.Code != "not_found" {
			t.Errorf("%s: got %d %+v", id, got.status, got.body)
		}
	}
	got := s.send(s.token("taco-bar", auth.Restaurant), http.MethodPut, "/restaurants/taco-bar/items/taco", item)
	if got.status != http.StatusNotFound {
		t.Errorf("item of an unregistered restaurant: got %d", got.status)
	}
}

func TestHealth(t *testing.T) {
	s := newServer(t)
	if got := s.send("", http.MethodGet, "/healthz", ""); got.status != http.StatusOK {
		t.Fatalf("got %d", got.status)
	}
}
