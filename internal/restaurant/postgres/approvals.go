package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/postgres/sqlcgen"
)

// AddApproval returns false when the order is already known.
func AddApproval(ctx context.Context, tx pgx.Tx, approval restaurant.Approval) (bool, error) {
	items, err := json.Marshal(approval.Items)
	if err != nil {
		return false, fmt.Errorf("encode items: %w", err)
	}
	added, err := sqlcgen.New(tx).InsertApproval(ctx, sqlcgen.InsertApprovalParams{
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
func CancelApproval(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, now time.Time) (bool, error) {
	cancelled, err := sqlcgen.New(tx).CancelApproval(ctx, sqlcgen.CancelApprovalParams{Now: now, OrderID: orderID})
	if err != nil {
		return false, fmt.Errorf("cancel approval: %w", err)
	}
	return cancelled == 1, nil
}
