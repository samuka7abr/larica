// Package provider is a notification provider that reaches no one: it only
// writes to the log.
package provider

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/notification/adapters/provider/sqlcgen"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/notification/domain"
	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/postgres"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrUnavailable means that nothing was delivered and it is worth trying again.
var ErrUnavailable = errors.New("notification provider unavailable")

// Migrate creates the memory of the provider.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return postgres.Migrate(ctx, pool, "notification_provider", migrations)
}

// Config chooses how the provider misbehaves.
type Config struct {
	// ErrorRate is the share of calls that fail before doing anything, from 0 to 1.
	ErrorRate float64
	// Latency is the delay of the answer. The delivery is done before it, so a
	// caller that gives up does not know what happened, as in real life.
	Latency time.Duration
}

// Simulator implements notification.Provider. It remembers what it delivered in
// the database, because the promise of idempotency must survive a restart.
type Simulator struct {
	pool   *pgxpool.Pool
	config Config
}

var _ app.Provider = (*Simulator)(nil)

// New refuses a rate outside of 0 to 1.
func New(pool *pgxpool.Pool, config Config) (*Simulator, error) {
	if !(config.ErrorRate >= 0 && config.ErrorRate <= 1) {
		return nil, fmt.Errorf("rate %v is not between 0 and 1", config.ErrorRate)
	}
	return &Simulator{pool: pool, config: config}, nil
}

// Send implements notification.Provider. The key of a delivery is the order and
// the kind of the notice.
func (s *Simulator) Send(ctx context.Context, message domain.Message) error {
	if rand.Float64() < s.config.ErrorRate { //nolint:gosec // a simulation does not need to be unpredictable
		return ErrUnavailable
	}
	key := message.OrderID.String() + ":" + string(message.Kind)
	added, err := sqlcgen.New(s.pool).InsertMessage(ctx, key)
	if err != nil {
		return fmt.Errorf("deliver: %w", err)
	}
	if added == 0 {
		return nil
	}
	// The customer is not in the log, on purpose.
	slog.InfoContext(ctx, "notification delivered", "order_id", message.OrderID, "kind", message.Kind, "text", message.Text)
	return backoff.Wait(ctx, s.config.Latency)
}
