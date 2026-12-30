package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

// MenuStore is what the menus need from the storage.
type MenuStore interface {
	Restaurants(ctx context.Context) ([]domain.Restaurant, error)
	Menu(ctx context.Context, restaurantID string) (domain.Menu, error)
	Quote(ctx context.Context, restaurantID string, itemIDs []string) (domain.Menu, error)
	SaveRestaurant(ctx context.Context, r domain.Restaurant) error
	SaveItem(ctx context.Context, restaurantID string, item domain.Item) error
}

// ApprovalStore keeps the orders to answer.
type ApprovalStore interface {
	// InTx runs do in one transaction, rolled back if it returns an error.
	InTx(ctx context.Context, do func(Tx) error) error
	PendingApprovals(ctx context.Context, restaurantID string, now time.Time) ([]domain.Approval, error)
}

// Tx is the approvals inside one transaction. A locked approval stays locked
// until it ends.
type Tx interface {
	ReadQuote(ctx context.Context, restaurantID string, itemIDs []string) (domain.Menu, error)
	// AddApproval returns false when the order is already known.
	AddApproval(ctx context.Context, approval domain.Approval) (bool, error)
	// LockApproval returns domain.ErrOrderNotFound for an unknown order.
	LockApproval(ctx context.Context, orderID uuid.UUID) (domain.Approval, error)
	// LockNextPending locks the oldest open order created until createdBefore,
	// skipping the locked ones. It returns domain.ErrOrderNotFound if none.
	LockNextPending(ctx context.Context, now, createdBefore time.Time) (domain.Approval, error)
	SaveAnswer(ctx context.Context, approval domain.Approval) error
	CancelApproval(ctx context.Context, orderID uuid.UUID, now time.Time) (bool, error)
	// Publish puts the answer of the approval in the outbox, to leave when the
	// transaction commits.
	Publish(ctx context.Context, eventID uuid.UUID, approval domain.Approval) error
}
