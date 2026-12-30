// Package pg stores payments.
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

	"github.com/samuka7abr/larica/internal/payment/adapters/events"
	"github.com/samuka7abr/larica/internal/payment/adapters/pg/sqlcgen"
	"github.com/samuka7abr/larica/internal/payment/app"
	"github.com/samuka7abr/larica/internal/payment/domain"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates every table used by the Payment service.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := worker.Migrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "payment", migrations)
}

// tx is app.Tx over one transaction.
type tx struct{ pgx.Tx }

// In is the payments inside a transaction that someone else ends.
func In(t pgx.Tx) app.Tx { return tx{t} }

// Publish puts the event in the outbox of the transaction.
func (t tx) Publish(ctx context.Context, eventID, orderID uuid.UUID, at time.Time, event domain.Event) error {
	message, err := events.Encode(ctx, eventID, orderID, at, event)
	if err != nil {
		return err
	}
	return outbox.Write(ctx, t.Tx, message)
}

// Insert returns false when the order already has a payment. A concurrent
// insert for the same order waits for the first one to finish.
func (t tx) Insert(ctx context.Context, p domain.Payment, now time.Time) (bool, error) {
	inserted, err := sqlcgen.New(t.Tx).InsertPayment(ctx, sqlcgen.InsertPaymentParams{
		OrderID:           p.OrderID,
		ID:                p.ID,
		CustomerID:        p.CustomerID,
		AmountCents:       p.AmountCents,
		Status:            string(p.Status),
		DeclineReason:     string(p.DeclineReason),
		ProviderReference: p.ProviderReference,
		Now:               now,
	})
	if err != nil {
		return false, fmt.Errorf("insert payment: %w", err)
	}
	return inserted == 1, nil
}

// Lock reads the payment of an order and holds it until tx ends.
func (t tx) Lock(ctx context.Context, orderID uuid.UUID) (domain.Payment, error) {
	row, err := sqlcgen.New(t.Tx).GetPaymentForUpdate(ctx, orderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Payment{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Payment{}, fmt.Errorf("read payment: %w", err)
	}
	return domain.Payment{
		ID:                row.ID,
		OrderID:           row.OrderID,
		CustomerID:        row.CustomerID,
		AmountCents:       row.AmountCents,
		Status:            domain.Status(row.Status),
		DeclineReason:     domain.DeclineReason(row.DeclineReason),
		ProviderReference: row.ProviderReference,
	}, nil
}

// Update stores the result of an operation.
func (t tx) Update(ctx context.Context, p domain.Payment, now time.Time) error {
	err := sqlcgen.New(t.Tx).UpdatePayment(ctx, sqlcgen.UpdatePaymentParams{
		OrderID:           p.OrderID,
		Status:            string(p.Status),
		DeclineReason:     string(p.DeclineReason),
		ProviderReference: p.ProviderReference,
		Now:               now,
	})
	if err != nil {
		return fmt.Errorf("update payment: %w", err)
	}
	return nil
}
