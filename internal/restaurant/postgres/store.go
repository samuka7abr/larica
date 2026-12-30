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
	return readMenu(ctx, s.queries, sqlcgen.ReadMenuParams{RestaurantID: restaurantID, Every: true})
}

// Quote is Menu with only those of itemIDs that exist.
func (s *Store) Quote(ctx context.Context, restaurantID string, itemIDs []string) (restaurant.Menu, error) {
	return readMenu(ctx, s.queries, sqlcgen.ReadMenuParams{RestaurantID: restaurantID, Ids: itemIDs})
}

// ReadQuote is Quote inside a transaction.
func (s *Store) ReadQuote(ctx context.Context, tx pgx.Tx, restaurantID string, itemIDs []string) (restaurant.Menu, error) {
	return readMenu(ctx, s.queries.WithTx(tx), sqlcgen.ReadMenuParams{RestaurantID: restaurantID, Ids: itemIDs})
}

func readMenu(ctx context.Context, queries *sqlcgen.Queries, params sqlcgen.ReadMenuParams) (restaurant.Menu, error) {
	rows, err := queries.ReadMenu(ctx, params)
	if err != nil {
		return restaurant.Menu{}, fmt.Errorf("read menu: %w", err)
	}
	if len(rows) == 0 {
		return restaurant.Menu{}, restaurant.ErrNotFound
	}
	menu := restaurant.Menu{Restaurant: toRestaurant(rows[0].Restaurant), Items: make([]restaurant.Item, 0, len(rows))}
	for _, row := range rows {
		if row.ItemID.Valid {
			menu.Items = append(menu.Items, restaurant.Item{
				ID: row.ItemID.String, Name: row.ItemName.String,
				PriceCents: row.PriceCents.Int64, Available: row.Available.Bool,
			})
		}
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
