// Command order runs the Order service.
package main

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/catalog"
	"github.com/samuka7abr/larica/internal/order/events"
	"github.com/samuka7abr/larica/internal/order/httpapi"
	orderpg "github.com/samuka7abr/larica/internal/order/postgres"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/kafka"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/service"
)

func main() { service.Main("order", run) }

func run(ctx context.Context) error {
	address, err := service.Env("HTTP_ADDR")
	if err != nil {
		return err
	}
	databaseURL, err := service.Env("DATABASE_URL")
	if err != nil {
		return err
	}
	brokers, err := service.Env("KAFKA_BROKERS")
	if err != nil {
		return err
	}
	secret, err := service.Env("JWT_SECRET")
	if err != nil {
		return err
	}
	timeouts, err := timeoutsConfig()
	if err != nil {
		return err
	}
	tokens, err := auth.NewTokens(secret, time.Now)
	if err != nil {
		return err
	}

	pool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := orderpg.Migrate(ctx, pool); err != nil {
		return err
	}

	producer, err := kafka.NewClient(brokers)
	if err != nil {
		return err
	}
	defer producer.Close()

	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	store := orderpg.NewStore(pool, newID)
	orders := app.NewService(store, catalog.Default(), newID, time.Now)
	saga := app.NewSaga(store, timeouts, time.Now)
	replies, err := consumer.New(brokers, "order", pool, events.Routes(saga.Apply)...)
	if err != nil {
		return err
	}
	defer replies.Close()

	return service.RunAll(ctx,
		outbox.NewRelay(pool, producer).Run,
		replies.Run,
		func(ctx context.Context) error {
			return service.ServeHTTP(ctx, address, httpapi.New(orders, tokens))
		},
	)
}

func timeoutsConfig() (timeouts order.Timeouts, err error) {
	timeouts.Restaurant, err = service.EnvOr("RESTAURANT_TIMEOUT", 5*time.Minute, time.ParseDuration)
	return timeouts, err
}
