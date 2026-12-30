// Command notification runs the Notification service.
package main

import (
	"context"
	"time"

	"github.com/samuka7abr/larica/internal/notification/adapters/events"
	"github.com/samuka7abr/larica/internal/notification/adapters/pg"
	"github.com/samuka7abr/larica/internal/notification/adapters/provider"
	"github.com/samuka7abr/larica/internal/notification/app"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

// connections is the least the pool of the consumer can grow to.
const connections = 12

func main() { service.Main("notification", run) }

func run(ctx context.Context, ready func()) error {
	databaseURL, err := service.Env("DATABASE_URL")
	if err != nil {
		return err
	}
	brokers, err := service.Env("KAFKA_BROKERS")
	if err != nil {
		return err
	}
	maxAge, err := service.EnvOr("NOTIFICATION_MAX_AGE", app.DefaultMaxAge, time.ParseDuration)
	if err != nil {
		return err
	}
	var config provider.Config
	if config.ErrorRate, err = service.EnvOr("NOTIFICATION_ERROR_RATE", 0, service.Rate); err != nil {
		return err
	}
	if config.Latency, err = service.EnvOr("NOTIFICATION_LATENCY", 0, time.ParseDuration); err != nil {
		return err
	}

	// The consumer applies several events at once: with the default of 4
	// connections they queue.
	pool, err := postgres.Open(ctx, databaseURL, postgres.AtLeast(connections))
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pg.Migrate(ctx, pool); err != nil {
		return err
	}
	if err := provider.Migrate(ctx, pool); err != nil {
		return err
	}
	simulator, err := provider.New(pool, config)
	if err != nil {
		return err
	}

	// The sender has its own connections, so that it and the consumer never wait
	// for each other.
	sending, err := postgres.Open(ctx, databaseURL, pg.LazyCommit)
	if err != nil {
		return err
	}
	defer sending.Close()

	sender := app.NewSender(pg.NewQueue(sending), simulator, time.Now)
	routes := events.Routes(app.NewNotices(maxAge, time.Now), pg.In)
	for i := range routes {
		routes[i] = routes[i].AfterCommit(sender.Wake)
	}
	consume := func(ctx context.Context) error {
		return worker.Run(ctx, brokers, "notification", pool, routes...)
	}
	ready()
	return service.RunAll(ctx, consume, sender.Run)
}
