// Package simulator is a payment provider that moves no money.
package simulator

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/payment"
	"github.com/samuka7abr/larica/internal/payment/simulator/sqlcgen"
	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/postgres"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate creates the memory of the provider.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return postgres.Migrate(ctx, pool, "simulator", migrations)
}

// Config chooses how the provider misbehaves. Rates go from 0 to 1.
type Config struct {
	// DeclineRate is the share of charges that are refused.
	DeclineRate float64
	// ErrorRate is the share of calls that fail before doing anything.
	ErrorRate float64
	// Latency is the delay of the answer. The operation is done before it, so
	// a caller that gives up does not know what happened, as in real life.
	Latency time.Duration
}

// Simulator implements payment.Provider. It remembers the operations in the
// database, because the promise of idempotency must survive a restart.
type Simulator struct {
	pool   *pgxpool.Pool
	config Config
}

var _ payment.Provider = (*Simulator)(nil)

// New needs a pool of its own: calls happen while the service holds a
// transaction open, and sharing connections could lock both.
func New(pool *pgxpool.Pool, config Config) (*Simulator, error) {
	for _, rate := range []float64{config.DeclineRate, config.ErrorRate} {
		if !(rate >= 0 && rate <= 1) {
			return nil, fmt.Errorf("rate %v is not between 0 and 1", rate)
		}
	}
	return &Simulator{pool: pool, config: config}, nil
}

// Charge implements payment.Provider.
func (s *Simulator) Charge(ctx context.Context, key string, amountCents int64) (payment.Charge, error) {
	operation := sqlcgen.InsertOperationParams{Approved: true}
	if happens(s.config.DeclineRate) {
		operation.Approved = false
		operation.DeclineReason = string(payment.DeclineInsufficientFunds)
		if happens(0.5) {
			operation.DeclineReason = string(payment.DeclineCardRefused)
		}
	}
	done, err := s.do(ctx, key, amountCents, operation)
	if err != nil {
		return payment.Charge{}, fmt.Errorf("charge: %w", err)
	}
	return payment.Charge{
		Reference:     done.Reference,
		Approved:      done.Approved,
		DeclineReason: payment.DeclineReason(done.DeclineReason),
	}, nil
}

// Refund implements payment.Provider.
func (s *Simulator) Refund(ctx context.Context, key, _ string, amountCents int64) error {
	if _, err := s.do(ctx, key, amountCents, sqlcgen.InsertOperationParams{Approved: true}); err != nil {
		return fmt.Errorf("refund: %w", err)
	}
	return nil
}

func (s *Simulator) do(ctx context.Context, key string, amountCents int64, operation sqlcgen.InsertOperationParams) (sqlcgen.SimulatedProviderOperation, error) {
	queries := sqlcgen.New(s.pool)
	done, err := queries.GetOperation(ctx, key)
	if !errors.Is(err, pgx.ErrNoRows) {
		return done, err
	}
	if happens(s.config.ErrorRate) {
		return done, payment.ErrUnavailable
	}

	operation.IdempotencyKey, operation.AmountCents = key, amountCents
	operation.Reference = "sim_" + uuid.NewString()
	if _, err := queries.InsertOperation(ctx, operation); err != nil {
		return done, err
	}
	if err := backoff.Wait(ctx, s.config.Latency); err != nil {
		return done, err
	}
	return queries.GetOperation(ctx, key) // may be from a concurrent call
}

func happens(rate float64) bool {
	return rand.Float64() < rate //nolint:gosec // a simulation does not need to be unpredictable
}
