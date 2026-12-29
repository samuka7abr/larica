package outbox

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/outbox/sqlcgen"
)

// DeletePublished deletes up to limit events published before the instant, and
// tells how many. Pending events stay, however old they are.
func DeletePublished(ctx context.Context, pool *pgxpool.Pool, before time.Time, limit int) (int64, error) {
	deleted, err := sqlcgen.New(pool).DeletePublished(ctx, sqlcgen.DeletePublishedParams{Before: before, Batch: int32(limit)}) //nolint:gosec // a batch is small
	if err != nil {
		return 0, fmt.Errorf("delete published events: %w", err)
	}
	return deleted, nil
}
