// Package restaurantclient reads the menu from the Restaurant service.
package restaurantclient

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	restaurantv1 "github.com/samuka7abr/larica/gen/larica/restaurant/v1"
	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/catalog"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

const (
	// A customer is waiting for the answer. The room above a second is for the
	// bursts, when the restaurant is slow to answer but not down.
	timeout = 3 * time.Second
	// The longest wait to try a connection again, so that orders are accepted
	// soon after the restaurant comes back.
	reconnectDelay = 5 * time.Second
	tokenTTL       = time.Minute
	subject        = "order"
	currency       = "BRL"
)

// Issuer signs the tokens of the calls between services.
type Issuer interface {
	Issue(subject string, ttl time.Duration) (string, error)
}

// Catalog asks the Restaurant service for a quote.
type Catalog struct {
	conn   *grpc.ClientConn
	client restaurantv1.CatalogServiceClient
	tokens Issuer
}

// Dial does not wait for the restaurant to be up.
func Dial(address string, tokens Issuer) (*Catalog, error) {
	reconnect := backoff.DefaultConfig
	reconnect.MaxDelay = reconnectDelay
	conn, err := grpc.NewClient(address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: reconnectDelay}),
		grpc.WithStatsHandler(telemetry.GRPCClientHandler()),
	)
	if err != nil {
		return nil, fmt.Errorf("dial the restaurant: %w", err)
	}
	return &Catalog{conn: conn, client: restaurantv1.NewCatalogServiceClient(conn), tokens: tokens}, nil
}

// Close closes the connection.
func (c *Catalog) Close() error { return c.conn.Close() }

// Lookup returns the restaurant with only the requested items, all available.
// It returns the errors of the catalog package.
func (c *Catalog) Lookup(ctx context.Context, restaurantID string, itemIDs []string) (catalog.Restaurant, error) {
	response, err := c.quote(ctx, restaurantID, itemIDs)
	if err != nil {
		return catalog.Restaurant{}, err
	}
	location := response.GetLocation()
	if location == nil {
		return catalog.Restaurant{}, fmt.Errorf("quote of %q has no location", restaurantID)
	}
	menu := make(map[string]*restaurantv1.MenuItem, len(response.GetItems()))
	for _, item := range response.GetItems() {
		menu[item.GetMenuItemId()] = item
	}
	items := make(map[string]catalog.Item, len(itemIDs))
	for _, id := range itemIDs {
		item, ok := menu[id]
		if !ok {
			return catalog.Restaurant{}, fmt.Errorf("%w: %q", catalog.ErrUnknownItem, id)
		}
		if !item.GetAvailable() {
			return catalog.Restaurant{}, fmt.Errorf("%w: %q", catalog.ErrItemUnavailable, id)
		}
		if got := item.GetPrice().GetCurrencyCode(); got != currency {
			return catalog.Restaurant{}, fmt.Errorf("price of %q is in %q, not %s", id, got, currency)
		}
		items[id] = catalog.Item{Name: item.GetName(), PriceCents: item.GetPrice().GetAmountCents(), Available: true}
	}
	return catalog.Restaurant{
		Location: order.Location{Latitude: location.GetLatitude(), Longitude: location.GetLongitude()},
		Items:    items,
	}, nil
}

func (c *Catalog) quote(ctx context.Context, restaurantID string, itemIDs []string) (*restaurantv1.QuoteResponse, error) {
	token, err := c.tokens.Issue(subject, tokenTTL)
	if err != nil {
		return nil, fmt.Errorf("issue the service token: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	response, err := c.client.Quote(
		metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token),
		&restaurantv1.QuoteRequest{RestaurantId: restaurantID, MenuItemIds: itemIDs},
	)
	switch status.Code(err) {
	case codes.OK:
		return response, nil
	case codes.NotFound:
		return nil, fmt.Errorf("%w: %q", catalog.ErrUnknownRestaurant, restaurantID)
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
		return nil, fmt.Errorf("%w: %w", catalog.ErrUnavailable, err)
	default:
		return nil, fmt.Errorf("quote the menu: %w", err)
	}
}
