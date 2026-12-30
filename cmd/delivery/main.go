// Command delivery finds a driver for each order and follows them until the
// customer has it.
package main

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery/adapters/events"
	"github.com/samuka7abr/larica/internal/delivery/adapters/grpcapi"
	"github.com/samuka7abr/larica/internal/delivery/adapters/pg"
	"github.com/samuka7abr/larica/internal/delivery/adapters/positions"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/redis"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

const (
	// A new delivery waits for the next round to get a driver, and the driver
	// for the next refresh to hear about it.
	assignInterval  = 100 * time.Millisecond
	refreshInterval = 250 * time.Millisecond
	// connections is the least the pool of the database can grow to.
	connections = 12
)

func main() { service.Main("delivery", run) }

type config struct {
	database, brokers, redis, secret, address string
	maxSpeed                                  float64 // km/h
	timeouts                                  domain.Timeouts
}

func configure() (config, error) {
	var c config
	var err error
	for name, value := range map[string]*string{
		"DATABASE_URL": &c.database, "KAFKA_BROKERS": &c.brokers, "REDIS_URL": &c.redis,
		"JWT_SECRET": &c.secret, "GRPC_ADDR": &c.address,
	} {
		if *value, err = service.Env(name); err != nil {
			return c, err
		}
	}
	if c.maxSpeed, err = service.EnvOr("MAX_DRIVER_SPEED_KMH", 150, positive); err != nil {
		return c, err
	}
	if c.timeouts.Search, err = service.EnvOr("DRIVER_SEARCH_TIMEOUT", 2*time.Minute, duration); err != nil {
		return c, err
	}
	c.timeouts.Pickup, err = service.EnvOr("PICKUP_TIMEOUT", 15*time.Minute, duration)
	return c, err
}

func positive(text string) (float64, error) {
	value, err := strconv.ParseFloat(text, 64)
	if err == nil && !(value > 0) {
		err = errors.New("must be positive")
	}
	return value, err
}

func duration(text string) (time.Duration, error) {
	value, err := time.ParseDuration(text)
	if err == nil && value <= 0 {
		err = errors.New("must be positive")
	}
	return value, err
}

func run(ctx context.Context, ready func()) error {
	c, err := configure()
	if err != nil {
		return err
	}
	tokens, err := auth.NewTokens(c.secret, auth.Driver, time.Now)
	if err != nil {
		return err
	}
	// It does not connect yet: deliveries are stored and end without Redis.
	client, err := redis.Open(c.redis)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	// The consumer, the assigner, the tracker and the confirmations of the
	// drivers ask at once: with the default of 4 connections they queue.
	pool, err := postgres.Open(ctx, c.database, postgres.AtLeast(connections))
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pg.Migrate(ctx, pool); err != nil {
		return err
	}

	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	deliveries := app.NewService(pg.NewStore(pool), c.timeouts, newID, time.Now)
	index := positions.NewIndex(client)
	assigner := app.NewAssigner(deliveries, index)
	tracker := app.NewTracker(deliveries, index, c.maxSpeed)
	return service.RunAll(ctx,
		func(ctx context.Context) error {
			route := events.Route(deliveries, pg.In).AfterCommit(assigner.Wake)
			return worker.Run(ctx, c.brokers, "delivery", pool, route)
		},
		func(ctx context.Context) error { return assigner.Run(ctx, assignInterval) },
		func(ctx context.Context) error { return tracker.Run(ctx, refreshInterval) },
		// Ready once the drivers can connect.
		func(ctx context.Context) error {
			return rpc.Serve(ctx, c.address, tokens, grpcapi.Register(deliveries, tracker), ready, grpcapi.KeepAlive(grpcapi.MaxConnectionAge))
		},
	)
}
