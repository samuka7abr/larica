// Package postgres stores orders together with the events they cause.
package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/events"
	"github.com/samuka7abr/larica/internal/order/postgres/sqlcgen"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates every table used by the Order service.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := worker.Migrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "order", migrations)
}

// Store is the only way to read and write orders.
type Store struct {
	pool  *pgxpool.Pool
	newID func() uuid.UUID
}

// NewStore receives the generator of event IDs.
func NewStore(pool *pgxpool.Pool, newID func() uuid.UUID) *Store {
	return &Store{pool: pool, newID: newID}
}

// Request identifies the request that created an order.
type Request struct {
	IdempotencyKey string
	Hash           []byte
}

// Create stores a new order and its events. It returns order.ErrDuplicateKey,
// and stores nothing, when the customer already used the key.
func (s *Store) Create(ctx context.Context, o *order.Order, request Request, changes []order.Event) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := sqlcgen.New(tx)
		// A concurrent request with the same key waits here for the first one.
		inserted, err := queries.InsertOrder(ctx, sqlcgen.InsertOrderParams{
			ID:               o.ID,
			CustomerID:       o.CustomerID,
			RestaurantID:     o.RestaurantID,
			Status:           string(o.Status),
			CancelReason:     string(o.CancelReason),
			PaymentID:        o.PaymentID,
			TotalCents:       o.TotalCents,
			PickupLatitude:   o.Pickup.Latitude,
			PickupLongitude:  o.Pickup.Longitude,
			DropoffAddress:   o.Dropoff.Text,
			DropoffLatitude:  o.Dropoff.Location.Latitude,
			DropoffLongitude: o.Dropoff.Location.Longitude,
			IdempotencyKey:   request.IdempotencyKey,
			RequestHash:      request.Hash,
			CreatedAt:        o.CreatedAt,
			UpdatedAt:        o.UpdatedAt,
			DeadlineAt:       nullable(o.Deadline),
		})
		if err != nil {
			return fmt.Errorf("insert order: %w", err)
		}
		if inserted == 0 {
			return order.ErrDuplicateKey
		}

		items := make([]sqlcgen.InsertItemsParams, len(o.Items))
		for i, item := range o.Items {
			items[i] = sqlcgen.InsertItemsParams{
				OrderID:        o.ID,
				Position:       int32(i), //nolint:gosec // the domain limits the number of items
				MenuItemID:     item.MenuItemID,
				Name:           item.Name,
				Quantity:       int32(item.Quantity), //nolint:gosec // the domain limits the quantity
				UnitPriceCents: item.UnitPriceCents,
			}
		}
		if _, err := queries.InsertItems(ctx, items); err != nil {
			return fmt.Errorf("insert order items: %w", err)
		}
		return s.writeEvents(ctx, tx, o, changes)
	})
}

// Get returns order.ErrNotFound when the order does not exist.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (*order.Order, error) {
	queries := sqlcgen.New(s.pool)
	row, err := queries.GetOrder(ctx, id)
	if err != nil {
		return nil, readError(err)
	}
	return load(ctx, queries, row)
}

// FindByKey returns the order created with the key and the hash of its request.
func (s *Store) FindByKey(ctx context.Context, customerID, key string) (*order.Order, []byte, error) {
	queries := sqlcgen.New(s.pool)
	row, err := queries.GetOrderByKey(ctx, sqlcgen.GetOrderByKeyParams{CustomerID: customerID, IdempotencyKey: key})
	if err != nil {
		return nil, nil, readError(err)
	}
	o, err := load(ctx, queries, row)
	return o, row.RequestHash, err
}

// Update changes an order in its own transaction. See UpdateTx.
func (s *Store) Update(ctx context.Context, id uuid.UUID, change func(*order.Order) ([]order.Event, error)) (*order.Order, error) {
	var updated *order.Order
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		updated, err = s.UpdateTx(ctx, tx, id, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// UpdateTx locks the order, applies the change and stores the result with its
// events. When change fails, nothing is stored and its error is returned.
func (s *Store) UpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, change func(*order.Order) ([]order.Event, error)) (*order.Order, error) {
	queries := sqlcgen.New(tx)
	row, err := queries.GetOrderForUpdate(ctx, id)
	if err != nil {
		return nil, readError(err)
	}
	o, err := load(ctx, queries, row)
	if err != nil {
		return nil, err
	}
	changes, err := change(o)
	if err != nil {
		return nil, err
	}
	err = queries.UpdateOrder(ctx, sqlcgen.UpdateOrderParams{
		ID:           o.ID,
		Status:       string(o.Status),
		CancelReason: string(o.CancelReason),
		PaymentID:    o.PaymentID,
		UpdatedAt:    o.UpdatedAt,
		DeadlineAt:   nullable(o.Deadline),
	})
	if err != nil {
		return nil, fmt.Errorf("update order: %w", err)
	}
	return o, s.writeEvents(ctx, tx, o, changes)
}

// UpdateExpired applies the change to the order whose deadline passed first. It
// returns order.ErrNotFound when there is none. Orders locked by someone else
// are skipped: they are being changed right now.
func (s *Store) UpdateExpired(ctx context.Context, now time.Time, change func(*order.Order) ([]order.Event, error)) (*order.Order, error) {
	var updated *order.Order
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, err := sqlcgen.New(tx).NextExpired(ctx, now)
		if err != nil {
			return readError(err)
		}
		updated, err = s.UpdateTx(ctx, tx, id, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// OldestOpen returns, for each status that is not final and has orders, since
// when the one stuck the longest is in it.
func (s *Store) OldestOpen(ctx context.Context) (map[order.Status]time.Time, error) {
	rows, err := sqlcgen.New(s.pool).OldestOpenOrders(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the oldest orders: %w", err)
	}
	since := make(map[order.Status]time.Time, len(rows))
	for _, row := range rows {
		since[order.Status(row.Status)] = row.Since.UTC()
	}
	return since, nil
}

func (s *Store) writeEvents(ctx context.Context, tx pgx.Tx, o *order.Order, changes []order.Event) error {
	messages := make([]outbox.Message, len(changes))
	for i, change := range changes {
		message, err := events.Encode(ctx, s.newID(), o.ID, o.UpdatedAt, change)
		if err != nil {
			return err
		}
		messages[i] = message
	}
	return outbox.Write(ctx, tx, messages...)
}

func nullable(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func readError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return order.ErrNotFound
	}
	return fmt.Errorf("read order: %w", err)
}

func load(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.Order) (*order.Order, error) {
	rows, err := queries.ListItems(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read order items: %w", err)
	}
	items := make([]order.Item, len(rows))
	for i, item := range rows {
		items[i] = order.Item{
			MenuItemID:     item.MenuItemID,
			Name:           item.Name,
			Quantity:       int(item.Quantity),
			UnitPriceCents: item.UnitPriceCents,
		}
	}
	var deadline time.Time
	if row.DeadlineAt != nil {
		deadline = row.DeadlineAt.UTC()
	}
	return &order.Order{
		Deadline: deadline,
		Draft: order.Draft{
			ID:           row.ID,
			CustomerID:   row.CustomerID,
			RestaurantID: row.RestaurantID,
			Pickup:       order.Location{Latitude: row.PickupLatitude, Longitude: row.PickupLongitude},
			Dropoff: order.Address{
				Text:     row.DropoffAddress,
				Location: order.Location{Latitude: row.DropoffLatitude, Longitude: row.DropoffLongitude},
			},
			Items: items,
		},
		Status:       order.Status(row.Status),
		CancelReason: order.CancelReason(row.CancelReason),
		PaymentID:    row.PaymentID,
		TotalCents:   row.TotalCents,
		CreatedAt:    row.CreatedAt.UTC(),
		UpdatedAt:    row.UpdatedAt.UTC(),
	}, nil
}
