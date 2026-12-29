package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/notification"
	"github.com/samuka7abr/larica/internal/notification/postgres/sqlcgen"
)

// The states of a notice.
const (
	Pending = "pending"
	Sent    = "sent"
	Skipped = "skipped"
)

// Order is an order reserved by a sender.
type Order struct {
	ID         uuid.UUID
	CustomerID string
	// Attempts that failed in a row.
	Attempts int
	lease    time.Time
}

// Notice is a recorded notice.
type Notice struct {
	notification.Notice
	State string
	Trace notification.Trace
}

// ClaimOrder reserves until leaseUntil an order with a known owner and pending
// notices. It returns false when none is due.
func ClaimOrder(ctx context.Context, pool *pgxpool.Pool, now, leaseUntil time.Time) (Order, bool, error) {
	row, err := sqlcgen.New(pool).ClaimOrder(ctx, sqlcgen.ClaimOrderParams{Now: now, LeaseUntil: leaseUntil})
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, false, nil
	}
	if err != nil {
		return Order{}, false, fmt.Errorf("claim order: %w", err)
	}
	return Order{ID: row.OrderID, CustomerID: row.CustomerID, Attempts: int(row.Attempts), lease: row.NextAttemptAt}, true, nil
}

// Release gives the order back, to be looked at again from next on.
func Release(ctx context.Context, pool *pgxpool.Pool, order Order, next time.Time, attempts int) error {
	err := sqlcgen.New(pool).ReleaseOrder(ctx, sqlcgen.ReleaseOrderParams{
		OrderID:       order.ID,
		LeaseUntil:    order.lease,
		NextAttemptAt: next,
		Attempts:      int32(attempts), //nolint:gosec // it would take centuries of retries to overflow
	})
	if err != nil {
		return fmt.Errorf("release order: %w", err)
	}
	return nil
}

// Notices returns those of an order, in the sequence of its life.
func Notices(ctx context.Context, pool *pgxpool.Pool, orderID uuid.UUID) ([]Notice, error) {
	rows, err := sqlcgen.New(pool).ListNotifications(ctx, orderID)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	found := make([]Notice, len(rows))
	for i, row := range rows {
		found[i] = Notice{
			Notice: notification.Notice{Kind: notification.Kind(row.Kind), Text: row.Message, Step: int(row.Step)},
			State:  row.State,
			Trace:  notification.Trace{Parent: row.Traceparent, State: row.Tracestate},
		}
	}
	return found, nil
}

// Mark closes a pending notice as Sent or Skipped.
func Mark(ctx context.Context, pool *pgxpool.Pool, orderID uuid.UUID, kind notification.Kind, state string, now time.Time) error {
	params := sqlcgen.MarkNotificationParams{OrderID: orderID, Kind: string(kind), State: state}
	if state == Sent {
		params.SentAt = &now
	}
	if err := sqlcgen.New(pool).MarkNotification(ctx, params); err != nil {
		return fmt.Errorf("mark notification: %w", err)
	}
	return nil
}
