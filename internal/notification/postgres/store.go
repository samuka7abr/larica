// Package postgres stores the notices of the orders.
package postgres

import (
	"context"
	"embed"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/notification"
	"github.com/samuka7abr/larica/internal/notification/postgres/sqlcgen"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates every table used by the Notification service.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := worker.Migrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "notification", migrations)
}

// SaveOrder registers the order. An empty customerID means that the owner is
// not known yet, and a known one is never replaced.
func SaveOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, customerID string, now time.Time) error {
	err := sqlcgen.New(tx).SaveOrder(ctx, sqlcgen.SaveOrderParams{OrderID: orderID, CustomerID: customerID, Now: now})
	if err != nil {
		return fmt.Errorf("save order: %w", err)
	}
	return nil
}

// AddNotice records a notice, and the order as SaveOrder does. It returns false
// when the order already has a notice of this kind.
func AddNotice(ctx context.Context, tx pgx.Tx, customerID string, event notification.Event, notice notification.Notice, now time.Time) (bool, error) {
	added, err := sqlcgen.New(tx).InsertNotification(ctx, sqlcgen.InsertNotificationParams{
		OrderID:     event.OrderID,
		CustomerID:  customerID,
		Kind:        string(notice.Kind),
		Message:     notice.Text,
		Step:        int32(notice.Step), //nolint:gosec // the steps are constants
		OccurredAt:  event.OccurredAt,
		Now:         now,
		Traceparent: event.Trace.Parent,
		Tracestate:  event.Trace.State,
	})
	if err != nil {
		return false, fmt.Errorf("insert notification: %w", err)
	}
	return added == 1, nil
}
