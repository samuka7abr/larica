package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

// Approvals keeps the orders that the restaurants have to answer.
type Approvals struct {
	store ApprovalStore
	newID func() uuid.UUID
	now   func() time.Time
}

// NewApprovals receives the storage, the generator of event IDs and the clock.
func NewApprovals(store ApprovalStore, newID func() uuid.UUID, now func() time.Time) *Approvals {
	return &Approvals{store: store, newID: newID, now: now}
}

// Pending returns the orders that the restaurant can still answer.
func (a *Approvals) Pending(ctx context.Context, restaurantID string) ([]domain.Approval, error) {
	return a.store.PendingApprovals(ctx, restaurantID, a.now())
}

// Accept accepts an order of the restaurant. If it can no longer prepare the
// order, it is rejected and the error is restaurant.ErrCannotPrepare.
func (a *Approvals) Accept(ctx context.Context, restaurantID string, orderID uuid.UUID) (domain.Approval, error) {
	return a.answer(ctx, restaurantID, orderID, domain.Accepted, a.acceptOrRefuse)
}

// Reject rejects an order of the restaurant.
func (a *Approvals) Reject(ctx context.Context, restaurantID string, orderID uuid.UUID, reason domain.Reason) (domain.Approval, error) {
	return a.answer(ctx, restaurantID, orderID, domain.Rejected,
		func(_ context.Context, _ Tx, approval *domain.Approval, now time.Time) (bool, error) {
			return approval.Reject(reason, now)
		})
}

// decision answers a locked approval, and tells whether it changed.
type decision func(ctx context.Context, tx Tx, approval *domain.Approval, now time.Time) (bool, error)

// answer decides with the row locked, and writes the event in the same
// transaction. An order of another restaurant does not exist.
func (a *Approvals) answer(ctx context.Context, restaurantID string, orderID uuid.UUID, want domain.ApprovalState, decide decision) (domain.Approval, error) {
	var approval domain.Approval
	var changed bool
	err := a.store.InTx(ctx, func(tx Tx) (err error) {
		if approval, err = tx.LockApproval(ctx, orderID); err != nil {
			return err
		}
		if approval.RestaurantID != restaurantID {
			return domain.ErrOrderNotFound
		}
		if changed, err = decide(ctx, tx, &approval, a.now()); err != nil || !changed {
			return err
		}
		return a.save(ctx, tx, approval)
	})
	if err != nil {
		return domain.Approval{}, err
	}
	// The rejection is saved, and the caller still has to know.
	if changed && approval.State != want {
		return approval, domain.ErrCannotPrepare
	}
	return approval, nil
}

// acceptOrRefuse accepts, unless the restaurant can no longer prepare the order.
func (a *Approvals) acceptOrRefuse(ctx context.Context, tx Tx, approval *domain.Approval, now time.Time) (bool, error) {
	if refused, err := a.refuse(ctx, tx, approval, now); refused || err != nil {
		return refused, err
	}
	return approval.Accept(now)
}

// refuse rejects an open order that the restaurant cannot prepare, and tells
// whether it did.
func (a *Approvals) refuse(ctx context.Context, tx Tx, approval *domain.Approval, now time.Time) (bool, error) {
	if !approval.Open(now) {
		return false, nil
	}
	ids := make([]string, len(approval.Items))
	for i, item := range approval.Items {
		ids[i] = item.MenuItemID
	}
	menu, err := tx.ReadQuote(ctx, approval.RestaurantID, ids)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return approval.Reject(domain.Closed, now)
	case err != nil:
		return false, err
	case !menu.Sells(approval.Items):
		return approval.Reject(domain.ItemUnavailable, now)
	}
	return false, nil
}

// Requested records an order to answer. It is rejected right away if the
// restaurant cannot prepare it.
func (a *Approvals) Requested(ctx context.Context, tx Tx, approval domain.Approval) error {
	now := a.now()
	approval.CreatedAt, approval.UpdatedAt = now, now
	if _, err := a.refuse(ctx, tx, &approval, now); err != nil {
		return fmt.Errorf("check order %s: %w", approval.OrderID, err)
	}
	added, err := tx.AddApproval(ctx, approval)
	if err != nil {
		return err
	}
	if !added || approval.State == domain.Pending {
		return nil
	}
	return a.publish(ctx, tx, approval)
}

// Cancelled drops the approval of an order that Order gave up on.
func (a *Approvals) Cancelled(ctx context.Context, tx Tx, orderID uuid.UUID) error {
	cancelled, err := tx.CancelApproval(ctx, orderID, a.now())
	if cancelled {
		slog.InfoContext(ctx, "approval cancelled", "order_id", orderID)
	}
	return err
}

// save writes the answer and its event.
func (a *Approvals) save(ctx context.Context, tx Tx, approval domain.Approval) error {
	if err := tx.SaveAnswer(ctx, approval); err != nil {
		return err
	}
	return a.publish(ctx, tx, approval)
}

// publish puts the answer in the outbox, in the transaction that decided it.
func (a *Approvals) publish(ctx context.Context, tx Tx, approval domain.Approval) error {
	id := a.newID()
	if err := tx.Publish(ctx, id, approval); err != nil {
		return err
	}
	slog.InfoContext(ctx, "order answered", "order_id", approval.OrderID, "event_id", id,
		"state", approval.State, "reason", approval.Reason)
	return nil
}
