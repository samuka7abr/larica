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
)

// ApprovalStore is what the approvals need from the storage. A method that takes
// a transaction uses only it, and a locked approval stays locked until it ends.
type ApprovalStore interface {
	PendingApprovals(ctx context.Context, restaurantID string, now time.Time) ([]restaurant.Approval, error)
	ReadQuote(ctx context.Context, tx pgx.Tx, restaurantID string, itemIDs []string) (restaurant.Menu, error)
	AddApproval(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) (bool, error)
	LockApproval(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (restaurant.Approval, error)
	LockNextPending(ctx context.Context, tx pgx.Tx, now, createdBefore time.Time) (restaurant.Approval, error)
	SaveAnswer(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error
	CancelApproval(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, now time.Time) (bool, error)
}

// Encoder makes the message that tells the answer of an approval.
type Encoder func(ctx context.Context, eventID uuid.UUID, approval restaurant.Approval) (outbox.Message, error)

// Approvals keeps the orders that the restaurants have to answer.
type Approvals struct {
	pool   *pgxpool.Pool
	store  ApprovalStore
	encode Encoder
	newID  func() uuid.UUID
	now    func() time.Time
}

// NewApprovals receives the database of the store, the encoder of the answers,
// the generator of event IDs and the clock.
func NewApprovals(pool *pgxpool.Pool, store ApprovalStore, encode Encoder, newID func() uuid.UUID, now func() time.Time) *Approvals {
	return &Approvals{pool: pool, store: store, encode: encode, newID: newID, now: now}
}

// Pending returns the orders that the restaurant can still answer.
func (a *Approvals) Pending(ctx context.Context, restaurantID string) ([]restaurant.Approval, error) {
	return a.store.PendingApprovals(ctx, restaurantID, a.now())
}

// Accept accepts an order of the restaurant. If it can no longer prepare the
// order, it is rejected and the error is restaurant.ErrCannotPrepare.
func (a *Approvals) Accept(ctx context.Context, restaurantID string, orderID uuid.UUID) (restaurant.Approval, error) {
	return a.answer(ctx, restaurantID, orderID, restaurant.Accepted, a.acceptOrRefuse)
}

// Reject rejects an order of the restaurant.
func (a *Approvals) Reject(ctx context.Context, restaurantID string, orderID uuid.UUID, reason restaurant.Reason) (restaurant.Approval, error) {
	return a.answer(ctx, restaurantID, orderID, restaurant.Rejected,
		func(_ context.Context, _ pgx.Tx, approval *restaurant.Approval, now time.Time) (bool, error) {
			return approval.Reject(reason, now)
		})
}

// decision answers a locked approval, and tells whether it changed.
type decision func(ctx context.Context, tx pgx.Tx, approval *restaurant.Approval, now time.Time) (bool, error)

// answer decides with the row locked, and writes the event in the same
// transaction. An order of another restaurant does not exist.
func (a *Approvals) answer(ctx context.Context, restaurantID string, orderID uuid.UUID, want restaurant.ApprovalState, decide decision) (restaurant.Approval, error) {
	var approval restaurant.Approval
	var changed bool
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) (err error) {
		if approval, err = a.store.LockApproval(ctx, tx, orderID); err != nil {
			return err
		}
		if approval.RestaurantID != restaurantID {
			return restaurant.ErrOrderNotFound
		}
		if changed, err = decide(ctx, tx, &approval, a.now()); err != nil || !changed {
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

// acceptOrRefuse accepts, unless the restaurant can no longer prepare the order.
func (a *Approvals) acceptOrRefuse(ctx context.Context, tx pgx.Tx, approval *restaurant.Approval, now time.Time) (bool, error) {
	if refused, err := a.refuse(ctx, tx, approval, now); refused || err != nil {
		return refused, err
	}
	return approval.Accept(now)
}

// refuse rejects an open order that the restaurant cannot prepare, and tells
// whether it did.
func (a *Approvals) refuse(ctx context.Context, tx pgx.Tx, approval *restaurant.Approval, now time.Time) (bool, error) {
	if !approval.Open(now) {
		return false, nil
	}
	ids := make([]string, len(approval.Items))
	for i, item := range approval.Items {
		ids[i] = item.MenuItemID
	}
	menu, err := a.store.ReadQuote(ctx, tx, approval.RestaurantID, ids)
	switch {
	case errors.Is(err, restaurant.ErrNotFound):
		return approval.Reject(restaurant.Closed, now)
	case err != nil:
		return false, err
	case !menu.Sells(approval.Items):
		return approval.Reject(restaurant.ItemUnavailable, now)
	}
	return false, nil
}

// Requested records an order to answer. It is rejected right away if the
// restaurant cannot prepare it.
func (a *Approvals) Requested(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	now := a.now()
	approval.CreatedAt, approval.UpdatedAt = now, now
	if _, err := a.refuse(ctx, tx, &approval, now); err != nil {
		return fmt.Errorf("check order %s: %w", approval.OrderID, err)
	}
	added, err := a.store.AddApproval(ctx, tx, approval)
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
	cancelled, err := a.store.CancelApproval(ctx, tx, orderID, a.now())
	if cancelled {
		slog.InfoContext(ctx, "approval cancelled", "order_id", orderID)
	}
	return err
}

// save writes the answer and its event.
func (a *Approvals) save(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	if err := a.store.SaveAnswer(ctx, tx, approval); err != nil {
		return err
	}
	return a.publish(ctx, tx, approval)
}

// publish puts the answer in the outbox, in the transaction that decided it.
func (a *Approvals) publish(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	id := a.newID()
	message, err := a.encode(ctx, id, approval)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "order answered", "order_id", approval.OrderID, "event_id", id,
		"state", approval.State, "reason", approval.Reason)
	return outbox.Write(ctx, tx, message)
}
