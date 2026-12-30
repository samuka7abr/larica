// Package worker runs what every event-driven service has: a consumer that
// writes to the database and a relay that publishes what was written.
package worker

import (
	"context"
	"time"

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

// Run consumes and publishes until ctx is done, and deletes the rows that have
// expired. The group is the service name.
func Run(ctx context.Context, brokers, group string, pool *pgxpool.Pool, routes ...consumer.Route) error {
	kept, err := retentionFromEnv()
	if err != nil {
		return err
	}
	producer, err := kafka.NewClient(brokers)
	if err != nil {
		return err
	}
	defer producer.Close()
	relay := outbox.NewRelay(pool, producer)
	// What a handler writes to the outbox leaves as soon as it is committed.
	woken := make([]consumer.Route, len(routes))
	for i, route := range routes {
		woken[i] = route.AfterCommit(relay.Wake)
	}
	events, err := consumer.New(brokers, group, pool, woken...)
	if err != nil {
		return err
	}
	defer events.Close()
	cleanup := func(ctx context.Context) error { return clean(ctx, pool, kept, time.Now, cleanupInterval) }
	return service.RunAll(ctx, relay.Run, events.Run, cleanup)
}

// RunFromEnv runs a service that is only a worker. It opens the database, and
// migrate prepares it. Then it calls ready.
func RunFromEnv(ctx context.Context, ready func(), group string, migrate func(context.Context, *pgxpool.Pool) error, routes ...consumer.Route) error {
	// Refuse a bad retention before opening anything.
	if _, err := retentionFromEnv(); err != nil {
		return err
	}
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
