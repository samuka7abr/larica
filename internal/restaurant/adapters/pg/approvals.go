package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/events"
	"github.com/samuka7abr/larica/internal/restaurant/adapters/pg/sqlcgen"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

// tx is app.Tx over one transaction.
type tx struct {
	pgx     pgx.Tx
	queries *sqlcgen.Queries
}

// In is the approvals inside a transaction that someone else ends.
func In(t pgx.Tx) app.Tx { return tx{pgx: t, queries: sqlcgen.New(t)} }

// InTx runs do in a transaction of its own.
func (s *Store) InTx(ctx context.Context, do func(app.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(t pgx.Tx) error { return do(In(t)) })
}

// Publish puts the answer in the outbox of the transaction.
func (t tx) Publish(ctx context.Context, eventID uuid.UUID, approval domain.Approval) error {
	message, err := events.Encode(ctx, eventID, approval)
	if err != nil {
		return err
	}
	return outbox.Write(ctx, t.pgx, message)
}

// storedItem is an item as the items column keeps it.
type storedItem struct {
	MenuItemID     string `json:"menu_item_id"`
	Name           string `json:"name"`
	Quantity       uint32 `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

// AddApproval returns false when the order is already known.
func (t tx) AddApproval(ctx context.Context, approval domain.Approval) (bool, error) {
	stored := make([]storedItem, len(approval.Items))
	for i, item := range approval.Items {
		stored[i] = storedItem(item)
	}
	items, err := json.Marshal(stored)
	if err != nil {
		return false, fmt.Errorf("encode items: %w", err)
	}
	added, err := t.queries.InsertApproval(ctx, sqlcgen.InsertApprovalParams{
		OrderID:      approval.OrderID,
		RestaurantID: approval.RestaurantID,
		Items:        items,
		ExpiresAt:    approval.ExpiresAt,
		State:        string(approval.State),
		Reason:       string(approval.Reason),
		Traceparent:  approval.Traceparent,
		CreatedAt:    approval.CreatedAt,
		UpdatedAt:    approval.UpdatedAt,
	})
	if err != nil {
		return false, fmt.Errorf("insert approval: %w", err)
	}
	return added == 1, nil
}

// CancelApproval does nothing for an order that the restaurant does not know.
// It locks the row, so it waits for an answer being given.
func (t tx) CancelApproval(ctx context.Context, orderID uuid.UUID, now time.Time) (bool, error) {
	cancelled, err := t.queries.CancelApproval(ctx, sqlcgen.CancelApprovalParams{Now: now, OrderID: orderID})
	if err != nil {
		return false, fmt.Errorf("cancel approval: %w", err)
	}
	return cancelled == 1, nil
}

// LockApproval returns restaurant.ErrOrderNotFound for an unknown order. The row
// stays locked until tx ends.
func (t tx) LockApproval(ctx context.Context, orderID uuid.UUID) (domain.Approval, error) {
	return locked(t.queries.LockApproval(ctx, orderID))
}

// LockNextPending locks the oldest open order created until createdBefore,
// skipping the locked ones. It returns restaurant.ErrOrderNotFound if there is none.
func (t tx) LockNextPending(ctx context.Context, now, createdBefore time.Time) (domain.Approval, error) {
	return locked(t.queries.LockNextPendingApproval(ctx, sqlcgen.LockNextPendingApprovalParams{
		Now: now, CreatedBefore: createdBefore,
	}))
}

// locked reads the answer of a query that locks one approval.
func locked(row sqlcgen.Approval, err error) (domain.Approval, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Approval{}, domain.ErrOrderNotFound
	}
	if err != nil {
		return domain.Approval{}, fmt.Errorf("lock approval: %w", err)
	}
	return toApproval(row)
}

// SaveAnswer writes the state of an approval locked by tx.
func (t tx) SaveAnswer(ctx context.Context, approval domain.Approval) error {
	err := t.queries.SaveAnswer(ctx, sqlcgen.SaveAnswerParams{
		OrderID:   approval.OrderID,
		State:     string(approval.State),
		Reason:    string(approval.Reason),
		UpdatedAt: approval.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("save answer: %w", err)
	}
	return nil
}

// PendingApprovals returns the orders that the restaurant can still answer, the
// oldest first.
func (s *Store) PendingApprovals(ctx context.Context, restaurantID string, now time.Time) ([]domain.Approval, error) {
	rows, err := s.queries.ListPendingApprovals(ctx, sqlcgen.ListPendingApprovalsParams{RestaurantID: restaurantID, Now: now})
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	approvals := make([]domain.Approval, len(rows))
	for i, row := range rows {
		if approvals[i], err = toApproval(row); err != nil {
			return nil, err
		}
	}
	return approvals, nil
}

func toApproval(row sqlcgen.Approval) (domain.Approval, error) {
	approval := domain.Approval{
		OrderID:      row.OrderID,
		RestaurantID: row.RestaurantID,
		ExpiresAt:    row.ExpiresAt,
		State:        domain.ApprovalState(row.State),
		Reason:       domain.Reason(row.Reason),
		Traceparent:  row.Traceparent,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	var stored []storedItem
	if err := json.Unmarshal(row.Items, &stored); err != nil {
		return domain.Approval{}, fmt.Errorf("decode items of %s: %w", row.OrderID, err)
	}
	approval.Items = make([]domain.ApprovalItem, len(stored))
	for i, item := range stored {
		approval.Items[i] = domain.ApprovalItem(item)
	}
	return approval, nil
}
