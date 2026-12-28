// Package postgres stores payments.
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

	"github.com/samuka7abr/larica/internal/payment"
	"github.com/samuka7abr/larica/internal/payment/postgres/sqlcgen"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound means that the order was never charged.
var ErrNotFound = errors.New("payment not found")

// Migrate creates every table used by the Payment service.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := outbox.Migrate(ctx, pool); err != nil {
		return err
	}
	if err := consumer.Migrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "payment", migrations)
}

// Insert returns false when the order already has a payment. A concurrent
// insert for the same order waits for the first one to finish.
func Insert(ctx context.Context, tx pgx.Tx, p payment.Payment, now time.Time) (bool, error) {
	inserted, err := sqlcgen.New(tx).InsertPayment(ctx, sqlcgen.InsertPaymentParams{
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
func Lock(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (payment.Payment, error) {
	row, err := sqlcgen.New(tx).GetPaymentForUpdate(ctx, orderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return payment.Payment{}, ErrNotFound
	}
	if err != nil {
		return payment.Payment{}, fmt.Errorf("read payment: %w", err)
	}
	return payment.Payment{
		ID:                row.ID,
		OrderID:           row.OrderID,
		CustomerID:        row.CustomerID,
		AmountCents:       row.AmountCents,
		Status:            payment.Status(row.Status),
		DeclineReason:     payment.DeclineReason(row.DeclineReason),
		ProviderReference: row.ProviderReference,
	}, nil
}

// Update stores the result of an operation.
func Update(ctx context.Context, tx pgx.Tx, p payment.Payment, now time.Time) error {
	err := sqlcgen.New(tx).UpdatePayment(ctx, sqlcgen.UpdatePaymentParams{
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
