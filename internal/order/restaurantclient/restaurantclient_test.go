package restaurantclient_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	restaurantv1 "github.com/samuka7abr/larica/gen/larica/restaurant/v1"
	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/catalog"
	"github.com/samuka7abr/larica/internal/order/restaurantclient"
	"github.com/samuka7abr/larica/internal/platform/auth"
)

// fake is a Restaurant service that answers what the test says.
type fake struct {
	restaurantv1.UnimplementedCatalogServiceServer
	answer func(context.Context, *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error)

	mu       sync.Mutex
	metadata metadata.MD
}

func (f *fake) Quote(ctx context.Context, request *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
	f.mu.Lock()
	f.metadata, _ = metadata.FromIncomingContext(ctx)
	f.mu.Unlock()
	return f.answer(ctx, request)
}

func (f *fake) header(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.metadata.Get(name), ",")
}

func serve(t *testing.T, address string, service *fake) (string, *grpc.Server) {
	t.Helper()
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	restaurantv1.RegisterCatalogServiceServer(server, service)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String(), server
}

func dial(t *testing.T, address string) (*restaurantclient.Catalog, *auth.Tokens) {
	t.Helper()
	tokens, err := auth.NewTokens(rand.Text()+rand.Text(), auth.Service, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	client, err := restaurantclient.Dial(address, tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, tokens
}

func item(id, name string, cents int64, available bool) *restaurantv1.MenuItem {
	return &restaurantv1.MenuItem{
		MenuItemId: id, Name: name, Available: available,
		Price: &commonv1.Money{AmountCents: cents, CurrencyCode: "BRL"},
	}
}

func quote(items ...*restaurantv1.MenuItem) func(context.Context, *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
	return func(context.Context, *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
		return &restaurantv1.QuoteResponse{
			Location: &commonv1.GeoPoint{Latitude: -23.5, Longitude: -46.6},
			Items:    items,
		}, nil
	}
}

func TestNamesPricesAndPositionComeFromTheAnswer(t *testing.T) {
	var asked *restaurantv1.QuoteRequest
	answer := quote(item("soda", "Soda", 700, true), item("fries", "French fries", 1290, true), item("extra", "Extra", 1, true))
	service := &fake{answer: func(ctx context.Context, r *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
		asked = r
		return answer(ctx, r)
	}}
	address, _ := serve(t, "127.0.0.1:0", service)
	client, tokens := dial(t, address)

	ctx, span := trace.NewTracerProvider().Tracer("test").Start(t.Context(), "create order")
	defer span.End()
	got, err := client.Lookup(ctx, "burger-house", []string{"fries", "soda"})
	if err != nil {
		t.Fatal(err)
	}

	if asked.GetRestaurantId() != "burger-house" || strings.Join(asked.GetMenuItemIds(), ",") != "fries,soda" {
		t.Errorf("asked %v", asked)
	}
	if got.Location != (order.Location{Latitude: -23.5, Longitude: -46.6}) || len(got.Items) != 2 {
		t.Errorf("got %+v", got)
	}
	if got.Items["fries"] != (catalog.Item{Name: "French fries", PriceCents: 1290, Available: true}) {
		t.Errorf("got %+v", got.Items["fries"])
	}
	token, _ := strings.CutPrefix(service.header("authorization"), "Bearer ")
	session, err := tokens.Session(token)
	if err != nil || session.Subject != "order" || time.Until(session.ExpiresAt) > time.Minute {
		t.Errorf("token %+v: %v", session, err)
	}
	if got := service.header("traceparent"); !strings.Contains(got, span.SpanContext().TraceID().String()) {
		t.Errorf("traceparent %q is not of the trace of the caller", got)
	}
}

func TestMissingAndUnavailableItems(t *testing.T) {
	address, _ := serve(t, "127.0.0.1:0", &fake{answer: quote(item("milkshake", "Milkshake", 1890, false))})
	client, _ := dial(t, address)

	if _, err := client.Lookup(t.Context(), "burger-house", []string{"sushi"}); !errors.Is(err, catalog.ErrUnknownItem) {
		t.Errorf("missing item: %v", err)
	}
	if _, err := client.Lookup(t.Context(), "burger-house", []string{"milkshake"}); !errors.Is(err, catalog.ErrItemUnavailable) {
		t.Errorf("unavailable item: %v", err)
	}
}

func TestFailedAnswers(t *testing.T) {
	for name, test := range map[string]struct {
		code codes.Code
		want error
	}{
		"unknown restaurant": {codes.NotFound, catalog.ErrUnknownRestaurant},
		"out of service":     {codes.Unavailable, catalog.ErrUnavailable},
		"overloaded":         {codes.ResourceExhausted, catalog.ErrUnavailable},
		"refused token":      {codes.Unauthenticated, nil},
	} {
		t.Run(name, func(t *testing.T) {
			address, _ := serve(t, "127.0.0.1:0", &fake{answer: func(context.Context, *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
				return nil, status.Error(test.code, "no")
			}})
			client, _ := dial(t, address)
			_, err := client.Lookup(t.Context(), "burger-house", []string{"soda"})
			switch {
			case test.want != nil && !errors.Is(err, test.want):
				t.Errorf("got %v, want %v", err, test.want)
			case test.want == nil && (err == nil || errors.Is(err, catalog.ErrUnavailable)):
				t.Errorf("got %v, want an internal error", err)
			}
		})
	}
}

// An answer that the contract does not allow must not become an order.
func TestInvalidAnswers(t *testing.T) {
	noPrice := item("soda", "Soda", 700, true)
	noPrice.Price = nil
	dollars := item("soda", "Soda", 700, true)
	dollars.Price.CurrencyCode = "USD"
	noLocation := func(context.Context, *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
		return &restaurantv1.QuoteResponse{Items: []*restaurantv1.MenuItem{item("soda", "Soda", 700, true)}}, nil
	}
	for name, answer := range map[string]func(context.Context, *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error){
		"no price": quote(noPrice), "other currency": quote(dollars), "no location": noLocation,
	} {
		t.Run(name, func(t *testing.T) {
			address, _ := serve(t, "127.0.0.1:0", &fake{answer: answer})
			client, _ := dial(t, address)
			if got, err := client.Lookup(t.Context(), "burger-house", []string{"soda"}); err == nil {
				t.Errorf("got %+v", got)
			}
		})
	}
}

func TestSlowRestaurantIsUnavailable(t *testing.T) {
	address, _ := serve(t, "127.0.0.1:0", &fake{answer: func(ctx context.Context, _ *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	client, _ := dial(t, address)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := client.Lookup(ctx, "burger-house", []string{"soda"})
	if !errors.Is(err, catalog.ErrUnavailable) || ctx.Err() != nil {
		t.Errorf("got %v, caller: %v", err, ctx.Err())
	}
}

// In a burst of orders the restaurant takes more than a second once in a
// while, and the customer is better served by waiting than by a 503.
func TestRestaurantThatTakesAWhileIsWaitedFor(t *testing.T) {
	answer := quote(item("soda", "Soda", 700, true))
	address, _ := serve(t, "127.0.0.1:0", &fake{answer: func(ctx context.Context, r *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(1500 * time.Millisecond): // how slow this restaurant is
			return answer(ctx, r)
		}
	}})
	client, _ := dial(t, address)

	if _, err := client.Lookup(t.Context(), "burger-house", []string{"soda"}); err != nil {
		t.Fatal(err)
	}
}

func TestRestaurantThatComesBackIsAskedAgain(t *testing.T) {
	service := &fake{answer: quote(item("soda", "Soda", 700, true))}
	address, server := serve(t, "127.0.0.1:0", service)
	server.Stop()
	client, _ := dial(t, address)
	if _, err := client.Lookup(t.Context(), "burger-house", []string{"soda"}); !errors.Is(err, catalog.ErrUnavailable) {
		t.Fatalf("stopped: %v", err)
	}

	serve(t, address, service)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	retry := time.NewTicker(100 * time.Millisecond)
	defer retry.Stop()
	for {
		_, err := client.Lookup(ctx, "burger-house", []string{"soda"})
		if err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("still failing: %v", err)
		case <-retry.C:
		}
	}
}
