// Command delivery runs the Delivery service: it finds a driver for each order
// and follows them over gRPC.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/events"
	"github.com/samuka7abr/larica/internal/delivery/grpcapi"
	"github.com/samuka7abr/larica/internal/delivery/positions"
	deliverypg "github.com/samuka7abr/larica/internal/delivery/postgres"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/redis"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

const name = "delivery"

const (
	// assignInterval is how often the deliveries that are due get a search.
	assignInterval = time.Second
	// refreshInterval is how stale the active deliveries of the pings can be.
	refreshInterval = time.Second
)

func main() { service.Main(name, run) }

type config struct {
	address, databaseURL, brokers, redisURL, secret string
	timeouts                                        delivery.Timeouts
	maxSpeed                                        float64 // km/h
}

func configure() (c config, err error) {
	for variable, value := range map[string]*string{
		"GRPC_ADDR": &c.address, "DATABASE_URL": &c.databaseURL, "KAFKA_BROKERS": &c.brokers,
		"REDIS_URL": &c.redisURL, "JWT_SECRET": &c.secret,
	} {
		if *value, err = service.Env(variable); err != nil {
			return c, err
		}
	}
	if c.timeouts.Search, err = service.EnvOr("DRIVER_SEARCH_TIMEOUT", 2*time.Minute, time.ParseDuration); err != nil {
		return c, err
	}
	if c.timeouts.Pickup, err = service.EnvOr("PICKUP_TIMEOUT", 15*time.Minute, time.ParseDuration); err != nil {
		return c, err
	}
	if c.maxSpeed, err = service.EnvOr("MAX_DRIVER_SPEED_KMH", delivery.DefaultMaxSpeed, service.Rate); err != nil {
		return c, err
	}
	// The comparison is also false for NaN.
	if c.timeouts.Search <= 0 || c.timeouts.Pickup <= 0 || !(c.maxSpeed > 0) {
		return c, fmt.Errorf("DRIVER_SEARCH_TIMEOUT, PICKUP_TIMEOUT and MAX_DRIVER_SPEED_KMH must be positive")
	}
	return c, nil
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
	cache, err := redis.Open(c.redisURL)
	if err != nil {
		return err
	}
	defer func() { _ = cache.Close() }()
	pool, err := postgres.Open(ctx, c.databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := deliverypg.Migrate(ctx, pool); err != nil {
		return err
	}

	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	deliveries := app.NewService(pool, c.timeouts, newID, time.Now)
	index := positions.NewIndex(cache)
	tracker := app.NewTracker(deliveries, index, c.maxSpeed)
	return service.RunAll(ctx,
		func(ctx context.Context) error {
			return worker.Run(ctx, c.brokers, name, pool, events.Route(deliveries))
		},
		func(ctx context.Context) error { return app.NewAssigner(deliveries, index).Run(ctx, assignInterval) },
		func(ctx context.Context) error { return tracker.Run(ctx, refreshInterval) },
		func(ctx context.Context) error {
			return rpc.Serve(ctx, c.address, tokens, grpcapi.Register(deliveries, tracker), ready,
				grpcapi.KeepAlive(grpcapi.MaxConnectionAge))
		},
	)
}
