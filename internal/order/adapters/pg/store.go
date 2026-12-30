// Package pg stores orders together with the events they cause.
package pg

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/order/adapters/events"
	"github.com/samuka7abr/larica/internal/order/adapters/pg/sqlcgen"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/domain"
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

// Store is the only way to read and write orders. It is app.Store, with each
// write in its own transaction.
type Store struct {
	pool      *pgxpool.Pool
	newID     func() uuid.UUID
	committed func()
}

// NewStore receives the generator of event IDs.
func NewStore(pool *pgxpool.Pool, newID func() uuid.UUID) *Store {
	return &Store{pool: pool, newID: newID, committed: func() {}}
}

// AfterCommit calls wake when a transaction of the Store itself, which may have
// written events, has committed. The consumer does the same for its own. wake
// must not block.
func (s *Store) AfterCommit(wake func()) { s.committed = wake }

// write runs do in a transaction of the Store.
func (s *Store) write(ctx context.Context, do func(pgx.Tx) error) error {
	if err := pgx.BeginFunc(ctx, s.pool, do); err != nil {
		return err
	}
	s.committed()
	return nil
}

// Create stores a new order and its events. It returns domain.ErrDuplicateKey,
// and stores nothing, when the customer already used the key.
func (s *Store) Create(ctx context.Context, o *domain.Order, request domain.Request, changes []domain.Event) error {
	return s.write(ctx, func(tx pgx.Tx) error {
		params := sqlcgen.InsertOrderParams{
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
		}
		for _, item := range o.Items {
			params.MenuItemIds = append(params.MenuItemIds, item.MenuItemID)
			params.Names = append(params.Names, item.Name)
			params.Quantities = append(params.Quantities, int32(item.Quantity)) //nolint:gosec // the domain limits the quantity
			params.UnitPrices = append(params.UnitPrices, item.UnitPriceCents)
		}
		// A concurrent request with the same key waits here for the first one.
		inserted, err := sqlcgen.New(tx).InsertOrder(ctx, params)
		if err != nil {
			return fmt.Errorf("insert order: %w", err)
		}
		if inserted == 0 {
			return domain.ErrDuplicateKey
		}
		return s.writeEvents(ctx, tx, o, changes)
	})
}

// Get returns domain.ErrNotFound when the order does not exist.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (*domain.Order, error) {
	queries := sqlcgen.New(s.pool)
	row, err := queries.GetOrder(ctx, id)
	if err != nil {
		return nil, readError(err)
	}
	return load(ctx, queries, row)
}

// FindByKey returns the order created with the key and the hash of its request.
func (s *Store) FindByKey(ctx context.Context, customerID, key string) (*domain.Order, []byte, error) {
	queries := sqlcgen.New(s.pool)
	row, err := queries.GetOrderByKey(ctx, sqlcgen.GetOrderByKeyParams{CustomerID: customerID, IdempotencyKey: key})
	if err != nil {
		return nil, nil, readError(err)
	}
	o, err := load(ctx, queries, row)
	return o, row.RequestHash, err
}

// Update changes an order in its own transaction. See txStore.Update.
func (s *Store) Update(ctx context.Context, id uuid.UUID, change domain.Change) (*domain.Order, error) {
	var updated *domain.Order
	err := s.write(ctx, func(tx pgx.Tx) (err error) {
		updated, err = s.In(tx).Update(ctx, id, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// txStore is app.Tx over one transaction.
type txStore struct {
	store *Store
	tx    pgx.Tx
}

// In is the orders inside a transaction that someone else ends.
func (s *Store) In(tx pgx.Tx) app.Tx { return txStore{s, tx} }

// Update locks the order, applies the change and stores the result with its
// events. When change fails, nothing is stored and its error is returned.
func (t txStore) Update(ctx context.Context, id uuid.UUID, change domain.Change) (*domain.Order, error) {
	queries := sqlcgen.New(t.tx)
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
	return o, t.store.writeEvents(ctx, t.tx, o, changes)
}

// UpdateExpired applies the change to the order whose deadline passed first. It
// returns domain.ErrNotFound when there is none. Orders locked by someone else
// are skipped: they are being changed right now.
func (s *Store) UpdateExpired(ctx context.Context, now time.Time, change domain.Change) (*domain.Order, error) {
	var updated *domain.Order
	// Not through write: most calls find nothing to expire.
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, err := sqlcgen.New(tx).NextExpired(ctx, now)
		if err != nil {
			return readError(err)
		}
		updated, err = s.In(tx).Update(ctx, id, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.committed()
	return updated, nil
}

// OldestOpen returns, for each status that is not final and has orders, since
// when the one stuck the longest is in it.
func (s *Store) OldestOpen(ctx context.Context) (map[domain.Status]time.Time, error) {
	rows, err := sqlcgen.New(s.pool).OldestOpenOrders(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the oldest orders: %w", err)
	}
	since := make(map[domain.Status]time.Time, len(rows))
	for _, row := range rows {
		since[domain.Status(row.Status)] = row.Since.UTC()
	}
	return since, nil
}

func (s *Store) writeEvents(ctx context.Context, tx pgx.Tx, o *domain.Order, changes []domain.Event) error {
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
		return domain.ErrNotFound
	}
	return fmt.Errorf("read order: %w", err)
}

func load(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.Order) (*domain.Order, error) {
	rows, err := queries.ListItems(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read order items: %w", err)
	}
	items := make([]domain.Item, len(rows))
	for i, item := range rows {
		items[i] = domain.Item{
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
	return &domain.Order{
		Deadline: deadline,
		Draft: domain.Draft{
			ID:           row.ID,
			CustomerID:   row.CustomerID,
			RestaurantID: row.RestaurantID,
			Pickup:       domain.Location{Latitude: row.PickupLatitude, Longitude: row.PickupLongitude},
			Dropoff: domain.Address{
				Text:     row.DropoffAddress,
				Location: domain.Location{Latitude: row.DropoffLatitude, Longitude: row.DropoffLongitude},
			},
			Items: items,
		},
		Status:       domain.Status(row.Status),
		CancelReason: domain.CancelReason(row.CancelReason),
		PaymentID:    row.PaymentID,
		TotalCents:   row.TotalCents,
		CreatedAt:    row.CreatedAt.UTC(),
		UpdatedAt:    row.UpdatedAt.UTC(),
	}, nil
}
