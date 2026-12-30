package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/postgres/sqlcgen"
)

// storedItem is an item as the items column keeps it.
type storedItem struct {
	MenuItemID     string `json:"menu_item_id"`
	Name           string `json:"name"`
	Quantity       uint32 `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

// AddApproval returns false when the order is already known.
func (s *Store) AddApproval(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) (bool, error) {
	stored := make([]storedItem, len(approval.Items))
	for i, item := range approval.Items {
		stored[i] = storedItem(item)
	}
	items, err := json.Marshal(stored)
	if err != nil {
		return false, fmt.Errorf("encode items: %w", err)
	}
	added, err := s.queries.WithTx(tx).InsertApproval(ctx, sqlcgen.InsertApprovalParams{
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
func (s *Store) CancelApproval(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, now time.Time) (bool, error) {
	cancelled, err := s.queries.WithTx(tx).CancelApproval(ctx, sqlcgen.CancelApprovalParams{Now: now, OrderID: orderID})
	if err != nil {
		return false, fmt.Errorf("cancel approval: %w", err)
	}
	return cancelled == 1, nil
}

// LockApproval returns restaurant.ErrOrderNotFound for an unknown order. The row
// stays locked until tx ends.
func (s *Store) LockApproval(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (restaurant.Approval, error) {
	return locked(s.queries.WithTx(tx).LockApproval(ctx, orderID))
}

// LockNextPending locks the oldest open order created until createdBefore,
// skipping the locked ones. It returns restaurant.ErrOrderNotFound if there is none.
func (s *Store) LockNextPending(ctx context.Context, tx pgx.Tx, now, createdBefore time.Time) (restaurant.Approval, error) {
	return locked(s.queries.WithTx(tx).LockNextPendingApproval(ctx, sqlcgen.LockNextPendingApprovalParams{
		Now: now, CreatedBefore: createdBefore,
	}))
}

// locked reads the answer of a query that locks one approval.
func locked(row sqlcgen.Approval, err error) (restaurant.Approval, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return restaurant.Approval{}, restaurant.ErrOrderNotFound
	}
	if err != nil {
		return restaurant.Approval{}, fmt.Errorf("lock approval: %w", err)
	}
	return toApproval(row)
}

// SaveAnswer writes the state of an approval locked by tx.
func (s *Store) SaveAnswer(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) error {
	err := s.queries.WithTx(tx).SaveAnswer(ctx, sqlcgen.SaveAnswerParams{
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
func (s *Store) PendingApprovals(ctx context.Context, restaurantID string, now time.Time) ([]restaurant.Approval, error) {
	rows, err := s.queries.ListPendingApprovals(ctx, sqlcgen.ListPendingApprovalsParams{RestaurantID: restaurantID, Now: now})
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	approvals := make([]restaurant.Approval, len(rows))
	for i, row := range rows {
		if approvals[i], err = toApproval(row); err != nil {
			return nil, err
		}
	}
	return approvals, nil
}

func toApproval(row sqlcgen.Approval) (restaurant.Approval, error) {
	approval := restaurant.Approval{
		OrderID:      row.OrderID,
		RestaurantID: row.RestaurantID,
		ExpiresAt:    row.ExpiresAt,
		State:        restaurant.ApprovalState(row.State),
		Reason:       restaurant.Reason(row.Reason),
		Traceparent:  row.Traceparent,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	var stored []storedItem
	if err := json.Unmarshal(row.Items, &stored); err != nil {
		return restaurant.Approval{}, fmt.Errorf("decode items of %s: %w", row.OrderID, err)
	}
	approval.Items = make([]restaurant.ApprovalItem, len(stored))
	for i, item := range stored {
		approval.Items[i] = restaurant.ApprovalItem(item)
	}
	return approval, nil
}
