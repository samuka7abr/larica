// Package postgres stores the menus of the restaurants.
package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/worker"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/postgres/sqlcgen"
)

const foreignKeyViolation = "23503"

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates every table used by the Restaurant service.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := worker.Migrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "restaurant", migrations)
}

// Store reads and writes restaurants and their items.
type Store struct {
	queries *sqlcgen.Queries
}

// NewStore uses an already migrated database.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{queries: sqlcgen.New(pool)} }

// Restaurants returns all of them, ordered by ID.
func (s *Store) Restaurants(ctx context.Context) ([]restaurant.Restaurant, error) {
	rows, err := s.queries.ListRestaurants(ctx)
	if err != nil {
		return nil, fmt.Errorf("list restaurants: %w", err)
	}
	all := make([]restaurant.Restaurant, len(rows))
	for i, row := range rows {
		all[i] = toRestaurant(row)
	}
	return all, nil
}

// Menu returns restaurant.ErrNotFound if the restaurant is not registered.
func (s *Store) Menu(ctx context.Context, restaurantID string) (restaurant.Menu, error) {
	return readMenu(ctx, s.queries, restaurantID)
}

// ReadMenu is Store.Menu inside a transaction.
func ReadMenu(ctx context.Context, tx pgx.Tx, restaurantID string) (restaurant.Menu, error) {
	return readMenu(ctx, sqlcgen.New(tx), restaurantID)
}

func readMenu(ctx context.Context, queries *sqlcgen.Queries, restaurantID string) (restaurant.Menu, error) {
	row, err := queries.GetRestaurant(ctx, restaurantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return restaurant.Menu{}, restaurant.ErrNotFound
	}
	if err != nil {
		return restaurant.Menu{}, fmt.Errorf("get restaurant: %w", err)
	}
	items, err := queries.ListItems(ctx, restaurantID)
	if err != nil {
		return restaurant.Menu{}, fmt.Errorf("list items: %w", err)
	}
	menu := restaurant.Menu{Restaurant: toRestaurant(row), Items: make([]restaurant.Item, len(items))}
	for i, item := range items {
		menu.Items[i] = restaurant.Item{ID: item.ID, Name: item.Name, PriceCents: item.PriceCents, Available: item.Available}
	}
	return menu, nil
}

// SaveRestaurant registers the restaurant or replaces what it had.
func (s *Store) SaveRestaurant(ctx context.Context, r restaurant.Restaurant) error {
	err := s.queries.UpsertRestaurant(ctx, sqlcgen.UpsertRestaurantParams{
		ID: r.ID, Name: r.Name, Latitude: r.Location.Latitude, Longitude: r.Location.Longitude,
	})
	if err != nil {
		return fmt.Errorf("save restaurant: %w", err)
	}
	return nil
}

// SaveItem adds or replaces an item. It returns restaurant.ErrNotFound if the
// restaurant is not registered.
func (s *Store) SaveItem(ctx context.Context, restaurantID string, item restaurant.Item) error {
	err := s.queries.UpsertItem(ctx, sqlcgen.UpsertItemParams{
		RestaurantID: restaurantID, ID: item.ID, Name: item.Name, PriceCents: item.PriceCents, Available: item.Available,
	})
	var failure *pgconn.PgError
	if errors.As(err, &failure) && failure.Code == foreignKeyViolation {
		return restaurant.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("save item: %w", err)
	}
	return nil
}

func toRestaurant(row sqlcgen.Restaurant) restaurant.Restaurant {
	return restaurant.Restaurant{
		ID: row.ID, Name: row.Name,
		Location: restaurant.Location{Latitude: row.Latitude, Longitude: row.Longitude},
	}
}
