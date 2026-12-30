package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/events"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

// Approvals keeps the orders that the restaurants have to answer.
type Approvals struct {
	pool  *pgxpool.Pool
	store *postgres.Store
	newID func() uuid.UUID
	now   func() time.Time
}

// NewApprovals receives an already migrated database, the generator of event
// IDs and the clock.
func NewApprovals(pool *pgxpool.Pool, newID func() uuid.UUID, now func() time.Time) *Approvals {
	return &Approvals{pool: pool, store: postgres.NewStore(pool), newID: newID, now: now}
}

// Pending returns the orders that the restaurant can still answer.
func (a *Approvals) Pending(ctx context.Context, restaurantID string) ([]restaurant.Approval, error) {
	return a.store.PendingApprovals(ctx, restaurantID, a.now())
}

// Accept accepts an order of the restaurant. If it can no longer prepare the
// order, it is rejected and the error is restaurant.ErrCannotPrepare.
func (a *Approvals) Accept(ctx context.Context, restaurantID string, orderID uuid.UUID) (restaurant.Approval, error) {
	return a.answer(ctx, restaurantID, orderID, a.acceptOrRefuse, restaurant.Accepted)
}

// acceptOrRefuse accepts, unless the restaurant can no longer prepare the order.
func (a *Approvals) acceptOrRefuse(ctx context.Context, tx pgx.Tx, approval *restaurant.Approval) (bool, error) {
	now := a.now()
	if approval.Open(now) {
		reason, err := refusal(ctx, tx, *approval)
		if err != nil {
			return false, err
		}
		if reason != "" {
			return approval.Reject(reason, now)
		}
	}
	return approval.Accept(now)
}

// Reject rejects an order of the restaurant.
func (a *Approvals) Reject(ctx context.Context, restaurantID string, orderID uuid.UUID, reason restaurant.Reason) (restaurant.Approval, error) {
	return a.answer(ctx, restaurantID, orderID, func(_ context.Context, _ pgx.Tx, approval *restaurant.Approval) (bool, error) {
		return approval.Reject(reason, a.now())
	}, restaurant.Rejected)
}

type decision func(context.Context, pgx.Tx, *restaurant.Approval) (bool, error)

// answer decides with the row locked, and writes the event in the same
// transaction. An order of another restaurant does not exist.
func (a *Approvals) answer(ctx context.Context, restaurantID string, orderID uuid.UUID, decide decision, want restaurant.ApprovalState) (restaurant.Approval, error) {
	var approval restaurant.Approval
	var changed bool
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) (err error) {
		if approval, err = postgres.LockApproval(ctx, tx, orderID); err != nil {
			return err
		}
		if approval.RestaurantID != restaurantID {
			return restaurant.ErrOrderNotFound
		}
		if changed, err = decide(ctx, tx, &approval); err != nil || !changed {
			return err
		}
		return a.save(ctx, tx, approval)
	})
	if err != nil {
		return restaurant.Approval{}, err
	}
	// The rejection is saved, and the caller still has to know.
	if changed && approval.State != want {
		return approval, restaurant.ErrCannotPrepare
	}
	return approval, nil
}

// Requested records an order to answer. It is rejected right away if the
// restaurant cannot prepare it.
func (a *Approvals) Requested(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	now := a.now()
	approval.CreatedAt, approval.UpdatedAt = now, now
	if approval.Open(now) {
		reason, err := refusal(ctx, tx, approval)
		if err != nil {
			return err
		}
		if reason != "" {
			if _, err := approval.Reject(reason, now); err != nil {
				return fmt.Errorf("reject order: %w", err)
			}
		}
	}
	added, err := postgres.AddApproval(ctx, tx, approval)
	if err != nil {
		return err
	}
	if !added || approval.State == restaurant.Pending {
		return nil
	}
	return a.publish(ctx, tx, approval)
}

// Cancelled drops the approval of an order that Order gave up on.
func (a *Approvals) Cancelled(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) error {
	cancelled, err := postgres.CancelApproval(ctx, tx, orderID, a.now())
	if cancelled {
		slog.InfoContext(ctx, "approval cancelled", "order_id", orderID)
	}
	return err
}

// save writes the answer and its event.
func (a *Approvals) save(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	if err := postgres.SaveAnswer(ctx, tx, approval); err != nil {
		return err
	}
	return a.publish(ctx, tx, approval)
}

// refusal is why the restaurant cannot prepare the order, or empty.
func refusal(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) (restaurant.Reason, error) {
	ids := make([]string, len(approval.Items))
	for i, item := range approval.Items {
		ids[i] = item.MenuItemID
	}
	menu, err := postgres.ReadQuote(ctx, tx, approval.RestaurantID, ids)
	switch {
	case errors.Is(err, restaurant.ErrNotFound):
		return restaurant.Closed, nil
	case err != nil:
		return "", err
	case !menu.Sells(approval.Items):
		return restaurant.ItemUnavailable, nil
	}
	return "", nil
}

// publish puts the answer in the outbox, in the transaction that decided it.
func (a *Approvals) publish(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	id := a.newID()
	message, err := events.Encode(ctx, id, approval)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "order answered", "order_id", approval.OrderID, "event_id", id,
		"state", approval.State, "reason", approval.Reason)
	return outbox.Write(ctx, tx, message)
}
