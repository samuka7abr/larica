package grpcapi_test

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	restaurantv1 "github.com/samuka7abr/larica/gen/larica/restaurant/v1"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/grpcapi"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/httpapi"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg"
	"github.com/samuka7abr/larica/internal/restaurant/app"
)

// The demo menu comes with the migrations.
const demo = "burger-house"

type env struct {
	client restaurantv1.CatalogServiceClient
	menu   *app.Menu
	secret string
}

func tokens(t testing.TB, secret string, audience auth.Audience) *auth.Tokens {
	t.Helper()
	signer, err := auth.NewTokens(secret, audience, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func setup(t testing.TB) env {
	t.Helper()
	pool := testenv.Pool(t, testenv.Database(t))
	if err := pg.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	e := env{menu: app.NewMenu(pg.NewStore(pool)), secret: rand.Text() + rand.Text()}
	address := testenv.FreeAddress(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	verifier := tokens(t, e.secret, auth.Service)
	go func() {
		done <- rpc.Serve(ctx, address, verifier, grpcapi.Register(e.menu), func() { close(ready) })
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	e.client = restaurantv1.NewCatalogServiceClient(conn)
	return e
}

func (e env) quote(t *testing.T, audience auth.Audience, restaurantID string, itemIDs ...string) (*restaurantv1.QuoteResponse, error) {
	t.Helper()
	token, err := tokens(t, e.secret, audience).Issue("order", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+token)
	return e.client.Quote(ctx, &restaurantv1.QuoteRequest{RestaurantId: restaurantID, MenuItemIds: itemIDs})
}

func TestQuoteHasTheRequestedItemsThatExist(t *testing.T) {
	e := setup(t)
	menu, err := e.menu.Get(t.Context(), demo)
	if err != nil {
		t.Fatal(err)
	}
	first, second := menu.Items[0], menu.Items[1]
	second.Available = false
	if err := e.menu.SaveItem(t.Context(), demo, second); err != nil {
		t.Fatal(err)
	}

	got, err := e.quote(t, auth.Service, demo, second.ID, "no-such-item", first.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	location := got.GetLocation()
	if location.GetLatitude() != menu.Location.Latitude || location.GetLongitude() != menu.Location.Longitude {
		t.Errorf("got location %v", location)
	}
	items := got.GetItems()
	slices.SortFunc(items, func(a, b *restaurantv1.MenuItem) int { return strings.Compare(a.GetMenuItemId(), b.GetMenuItemId()) })
	if len(items) != 2 {
		t.Fatalf("got items %v", items)
	}
	for i, want := range menu.Items[:2] {
		item := items[i]
		if item.GetMenuItemId() != want.ID || item.GetName() != want.Name ||
			item.GetPrice().GetAmountCents() != want.PriceCents || item.GetPrice().GetCurrencyCode() != "BRL" ||
			item.GetAvailable() != (i == 0) {
			t.Errorf("got %v, want %+v", item, want)
		}
	}
}

func TestQuoteWithoutAnyItemStillHasTheRestaurant(t *testing.T) {
	e := setup(t)
	for name, ids := range map[string][]string{
		"none asked":   nil,
		"none known":   {"no-such-item"},
		"not even IDs": {"Not An ID", "nul\x00"},
	} {
		got, err := e.quote(t, auth.Service, demo, ids...)
		if err != nil || got.GetLocation() == nil || len(got.GetItems()) != 0 {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}

func TestQuoteOfAnUnknownRestaurantIsNotFound(t *testing.T) {
	e := setup(t)
	for _, id := range []string{"no-such-place", "Not An ID", ""} {
		if _, err := e.quote(t, auth.Service, id, "x"); status.Code(err) != codes.NotFound {
			t.Errorf("%q: got %v", id, err)
		}
	}
}

func TestOnlyServicesAreQuoted(t *testing.T) {
	e := setup(t)
	for _, audience := range []auth.Audience{auth.Customer, auth.Driver, auth.Restaurant} {
		if _, err := e.quote(t, audience, demo); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: got %v", audience, err)
		}
	}
	if _, err := e.client.Quote(t.Context(), &restaurantv1.QuoteRequest{RestaurantId: demo}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no token: got %v", err)
	}
}

func TestPriceChangedByHTTPIsInTheNextQuote(t *testing.T) {
	e := setup(t)
	menu, err := e.menu.Get(t.Context(), demo)
	if err != nil {
		t.Fatal(err)
	}
	item := menu.Items[0]
	before, err := e.quote(t, auth.Service, demo, item.ID)
	if err != nil || before.GetItems()[0].GetPrice().GetAmountCents() != item.PriceCents {
		t.Fatalf("got %v, %v", before, err)
	}

	owners := tokens(t, e.secret, auth.Restaurant)
	token, err := owners.Issue(demo, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/restaurants/"+demo+"/items/"+item.ID,
		strings.NewReader(`{"name":"New name","price_cents":12345,"available":true}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	httpapi.New(e.menu, nil, owners).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("got %d: %s", response.Code, response.Body)
	}

	after, err := e.quote(t, auth.Service, demo, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.GetItems()[0]; got.GetPrice().GetAmountCents() != 12345 || got.GetName() != "New name" {
		t.Errorf("got %v", got)
	}
}

// BenchmarkQuote is the call that POST /orders waits for: two items, asked by
// many customers at once.
func BenchmarkQuote(b *testing.B) {
	e := setup(b)
	token, err := tokens(b, e.secret, auth.Service).Issue("order", time.Hour)
	if err != nil {
		b.Fatal(err)
	}
	ctx := metadata.AppendToOutgoingContext(b.Context(), "authorization", "Bearer "+token)
	request := &restaurantv1.QuoteRequest{RestaurantId: demo, MenuItemIds: []string{"classic-burger", "soda"}}
	b.SetParallelism(2)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := e.client.Quote(ctx, request); err != nil {
				b.Error(err)
				return
			}
		}
	})
}
