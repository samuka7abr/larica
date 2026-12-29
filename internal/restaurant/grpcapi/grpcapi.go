// Package grpcapi quotes the menus to the other services.
package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	restaurantv1 "github.com/samuka7abr/larica/gen/larica/restaurant/v1"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/app"
)

const currency = "BRL"

// Register returns what rpc.Serve needs. The tokens must be those of services.
func Register(menu *app.Menu) func(grpc.ServiceRegistrar) {
	return func(registrar grpc.ServiceRegistrar) {
		restaurantv1.RegisterCatalogServiceServer(registrar, &api{menu: menu})
	}
}

type api struct {
	restaurantv1.UnimplementedCatalogServiceServer
	menu *app.Menu
}

// Quote returns the requested items that exist, available or not.
func (a *api) Quote(ctx context.Context, request *restaurantv1.QuoteRequest) (*restaurantv1.QuoteResponse, error) {
	menu, err := a.menu.Get(ctx, request.GetRestaurantId())
	switch {
	case errors.Is(err, restaurant.ErrNotFound):
		return nil, status.Error(codes.NotFound, err.Error())
	case err != nil && ctx.Err() != nil: // the caller is gone
		return nil, status.FromContextError(ctx.Err()).Err()
	case err != nil:
		slog.ErrorContext(ctx, "quote failed", "restaurant_id", request.GetRestaurantId(), "error", err)
		return nil, status.Error(codes.Internal, "internal error")
	}

	wanted := make(map[string]bool, len(request.GetMenuItemIds()))
	for _, id := range request.GetMenuItemIds() {
		wanted[id] = true
	}
	response := &restaurantv1.QuoteResponse{
		Location: &commonv1.GeoPoint{Latitude: menu.Location.Latitude, Longitude: menu.Location.Longitude},
	}
	for _, item := range menu.Items {
		if wanted[item.ID] {
			response.Items = append(response.Items, &restaurantv1.MenuItem{
				MenuItemId: item.ID,
				Name:       item.Name,
				Price:      &commonv1.Money{CurrencyCode: currency, AmountCents: item.PriceCents},
				Available:  item.Available,
			})
		}
	}
	return response, nil
}
