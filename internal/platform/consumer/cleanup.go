package consumer

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DeleteProcessed forgets up to limit events applied before the instant, and
// tells how many. A forgotten event that is delivered again is applied again,
// so the instant must be older than what the topics keep.
func DeleteProcessed(ctx context.Context, pool *pgxpool.Pool, before time.Time, limit int) (int64, error) {
	// Rows another instance is deleting are left to it.
	tag, err := pool.Exec(ctx, `DELETE FROM processed_events WHERE event_id = ANY(ARRAY(
		SELECT event_id FROM processed_events WHERE processed_at < $1
		ORDER BY processed_at LIMIT $2 FOR UPDATE SKIP LOCKED))`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("delete processed events: %w", err)
	}
	return tag.RowsAffected(), nil
}
