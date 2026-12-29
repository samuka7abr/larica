// Command order runs the Order service.
package main

import (
	"context"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order"
	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/events"
	"github.com/samuka7abr/larica/internal/order/httpapi"
	orderpg "github.com/samuka7abr/larica/internal/order/postgres"
	"github.com/samuka7abr/larica/internal/order/restaurantclient"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/cors"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

func main() { service.Main("order", run) }

func run(ctx context.Context, ready func()) error {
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
	restaurantAddress, err := service.Env("RESTAURANT_ADDR")
	if err != nil {
		return err
	}
	// The page orders from another origin. Without it, no page can.
	allowPage, err := cors.New(os.Getenv("WEB_ORIGIN"))
	if err != nil {
		return err
	}
	timeouts, err := timeoutsConfig()
	if err != nil {
		return err
	}
	tokens, err := auth.NewTokens(secret, auth.Customer, time.Now)
	if err != nil {
		return err
	}

	services, err := auth.NewTokens(secret, auth.Service, time.Now)
	if err != nil {
		return err
	}
	// It does not connect yet: Order starts with Restaurant down.
	menu, err := restaurantclient.Dial(restaurantAddress, services)
	if err != nil {
		return err
	}
	defer func() { _ = menu.Close() }()

	pool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := orderpg.Migrate(ctx, pool); err != nil {
		return err
	}

	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	store := orderpg.NewStore(pool, newID)
	orders := app.NewService(store, menu, timeouts, newID, time.Now)
	saga := app.NewSaga(store, timeouts, time.Now)
	return service.RunAll(ctx,
		saga.RunExpiration,
		saga.RunAgeMetric,
		func(ctx context.Context) error {
			return worker.Run(ctx, brokers, "order", pool, events.Routes(saga.Apply)...)
		},
		func(ctx context.Context) error {
			return service.ServeHTTP(ctx, address, allowPage(httpapi.New(orders, tokens)), ready)
		},
	)
}

func timeoutsConfig() (timeouts order.Timeouts, err error) {
	if timeouts.Payment, err = service.EnvOr("PAYMENT_TIMEOUT", 2*time.Minute, time.ParseDuration); err != nil {
		return timeouts, err
	}
	if timeouts.Restaurant, err = service.EnvOr("RESTAURANT_TIMEOUT", 5*time.Minute, time.ParseDuration); err != nil {
		return timeouts, err
	}
	timeouts.Delivery, err = service.EnvOr("DELIVERY_TIMEOUT", 10*time.Minute, time.ParseDuration)
	return timeouts, err
}
