// Package worker runs what every event-driven service has: a consumer that
// writes to the database and a relay that publishes what was written.
package worker

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/kafka"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/service"
)

// Migrate creates the tables needed by Run.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if err := outbox.Migrate(ctx, pool); err != nil {
		return err
	}
	return consumer.Migrate(ctx, pool)
}

// Run consumes and publishes until ctx is done. The group is the service name.
func Run(ctx context.Context, brokers, group string, pool *pgxpool.Pool, routes ...consumer.Route) error {
	producer, err := kafka.NewClient(brokers)
	if err != nil {
		return err
	}
	defer producer.Close()
	events, err := consumer.New(brokers, group, pool, routes...)
	if err != nil {
		return err
	}
	defer events.Close()
	return service.RunAll(ctx, outbox.NewRelay(pool, producer).Run, events.Run)
}

// RunFromEnv runs a service that is only a worker. It opens the database, and
// migrate prepares it. Then it calls ready.
func RunFromEnv(ctx context.Context, ready func(), group string, migrate func(context.Context, *pgxpool.Pool) error, routes ...consumer.Route) error {
	brokers, err := service.Env("KAFKA_BROKERS")
	if err != nil {
		return err
	}
	databaseURL, err := service.Env("DATABASE_URL")
	if err != nil {
		return err
	}
	pool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := migrate(ctx, pool); err != nil {
		return err
	}
	ready()
	return Run(ctx, brokers, group, pool, routes...)
}
