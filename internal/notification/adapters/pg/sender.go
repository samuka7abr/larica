package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/notification/adapters/pg/sqlcgen"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/notification/domain"
)

// LazyCommit is a pool option for the sender: a commit does not wait for the
// disk. All that a crash of Postgres can lose there, a reservation or a mark,
// only makes a notice be sent again, and the provider knows it already has it.
func LazyCommit(config *pgxpool.Config) {
	config.ConnConfig.RuntimeParams["synchronous_commit"] = "off"
}

// Queue is app.Queue over Postgres.
type Queue struct{ pool *pgxpool.Pool }

// NewQueue uses a migrated database. Its pool may take LazyCommit.
func NewQueue(pool *pgxpool.Pool) *Queue { return &Queue{pool: pool} }

// ClaimOrder reserves until leaseUntil an order with a known owner and pending
// notices. It returns false when none is due.
func (q *Queue) ClaimOrder(ctx context.Context, now, leaseUntil time.Time) (app.Order, bool, error) {
	rows, err := sqlcgen.New(q.pool).ClaimOrder(ctx, sqlcgen.ClaimOrderParams{Now: now, LeaseUntil: leaseUntil})
	if err != nil {
		return app.Order{}, false, fmt.Errorf("claim order: %w", err)
	}
	if len(rows) == 0 {
		return app.Order{}, false, nil
	}
	first := rows[0]
	order := app.Order{ID: first.OrderID, CustomerID: first.CustomerID, Attempts: int(first.Attempts), ClaimedUntil: first.NextAttemptAt}
	for _, row := range rows {
		order.Notices = append(order.Notices, app.Notice{
			Notice: domain.Notice{Kind: domain.Kind(row.Kind), Text: row.Message, Step: int(row.Step)},
			State:  app.State(row.State),
			Trace:  domain.Trace{Parent: row.Traceparent, State: row.Tracestate},
		})
	}
	return order, true, nil
}

// Release gives the order back, to be looked at again from next on.
func (q *Queue) Release(ctx context.Context, order app.Order, next time.Time, attempts int) error {
	err := sqlcgen.New(q.pool).ReleaseOrder(ctx, sqlcgen.ReleaseOrderParams{
		OrderID:       order.ID,
		LeaseUntil:    order.ClaimedUntil,
		NextAttemptAt: next,
		Attempts:      int32(attempts), //nolint:gosec // it would take centuries of retries to overflow
	})
	if err != nil {
		return fmt.Errorf("release order: %w", err)
	}
	return nil
}

// Mark closes a pending notice as Sent or Skipped.
func (q *Queue) Mark(ctx context.Context, orderID uuid.UUID, kind domain.Kind, state app.State, now time.Time) error {
	params := sqlcgen.MarkNotificationParams{OrderID: orderID, Kind: string(kind), State: string(state)}
	if state == app.Sent {
		params.SentAt = &now
	}
	if err := sqlcgen.New(q.pool).MarkNotification(ctx, params); err != nil {
		return fmt.Errorf("mark notification: %w", err)
	}
	return nil
}
