package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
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

// LazyCommit is a pool option for the sender: a commit does not wait for the
// disk. All that a crash of Postgres can lose there, a reservation or a mark,
// only makes a notice be sent again, and the provider knows it already has it.
func LazyCommit(config *pgxpool.Config) {
	config.ConnConfig.RuntimeParams["synchronous_commit"] = "off"
}

// Order is an order reserved by a sender.
type Order struct {
	ID         uuid.UUID
	CustomerID string
	// Attempts that failed in a row.
	Attempts int
	// Notices of the order, sent or not, in the sequence of its life.
	Notices []Notice
	lease   time.Time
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
	rows, err := sqlcgen.New(pool).ClaimOrder(ctx, sqlcgen.ClaimOrderParams{Now: now, LeaseUntil: leaseUntil})
	if err != nil {
		return Order{}, false, fmt.Errorf("claim order: %w", err)
	}
	if len(rows) == 0 {
		return Order{}, false, nil
	}
	first := rows[0]
	order := Order{ID: first.OrderID, CustomerID: first.CustomerID, Attempts: int(first.Attempts), lease: first.NextAttemptAt}
	for _, row := range rows {
		order.Notices = append(order.Notices, Notice{
			Notice: notification.Notice{Kind: notification.Kind(row.Kind), Text: row.Message, Step: int(row.Step)},
			State:  row.State,
			Trace:  notification.Trace{Parent: row.Traceparent, State: row.Tracestate},
		})
	}
	return order, true, nil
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
