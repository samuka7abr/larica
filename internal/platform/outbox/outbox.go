// Package outbox stores events in the same transaction as the change that
// caused them, to be published to Kafka later.
package outbox

import (
	"context"
	"embed"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/outbox/sqlcgen"
	"github.com/samuka7abr/larica/internal/platform/postgres"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Message is an event ready to be published.
type Message struct {
	EventID uuid.UUID
	Topic   string
	Key     string
	Payload []byte
}

// Migrate creates the outbox table.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return postgres.Migrate(ctx, pool, "outbox", migrations)
}

// Write adds the messages to the outbox. They exist only if tx commits.
func Write(ctx context.Context, tx pgx.Tx, messages ...Message) error {
	queries := sqlcgen.New(tx)
	for _, m := range messages {
		err := queries.InsertMessage(ctx, sqlcgen.InsertMessageParams(m))
		if err != nil {
			return fmt.Errorf("write event %s to the outbox: %w", m.EventID, err)
		}
	}
	return nil
}
