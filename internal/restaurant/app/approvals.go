package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/events"
	"github.com/samuka7abr/larica/internal/restaurant/postgres"
)

// Approvals keeps the orders that the restaurants have to answer.
type Approvals struct {
	newID func() uuid.UUID
	now   func() time.Time
}

// NewApprovals receives the generator of event IDs and the clock.
func NewApprovals(newID func() uuid.UUID, now func() time.Time) *Approvals {
	return &Approvals{newID: newID, now: now}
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

// refusal is why the restaurant cannot prepare the order, or empty.
func refusal(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) (restaurant.Reason, error) {
	menu, err := postgres.ReadMenu(ctx, tx, approval.RestaurantID)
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
