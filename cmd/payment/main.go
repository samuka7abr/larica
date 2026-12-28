// Command payment runs the Payment service.
package main

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/payment/app"
	"github.com/samuka7abr/larica/internal/payment/events"
	paymentpg "github.com/samuka7abr/larica/internal/payment/postgres"
	"github.com/samuka7abr/larica/internal/payment/simulator"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

func main() { service.Main("payment", run) }

func run(ctx context.Context, ready func()) error {
	databaseURL, err := service.Env("DATABASE_URL")
	if err != nil {
		return err
	}
	brokers, err := service.Env("KAFKA_BROKERS")
	if err != nil {
		return err
	}
	config, err := simulatorConfig()
	if err != nil {
		return err
	}

	pool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := paymentpg.Migrate(ctx, pool); err != nil {
		return err
	}
	providerPool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer providerPool.Close()
	if err := simulator.Migrate(ctx, providerPool); err != nil {
		return err
	}
	provider, err := simulator.New(providerPool, config)
	if err != nil {
		return err
	}

	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	ready()
	return worker.Run(ctx, brokers, "payment", pool, events.Route(app.NewService(provider, newID, time.Now)))
}

func simulatorConfig() (config simulator.Config, err error) {
	if config.DeclineRate, err = service.EnvOr("PAYMENT_DECLINE_RATE", 0, service.Rate); err != nil {
		return config, err
	}
	if config.ErrorRate, err = service.EnvOr("PAYMENT_ERROR_RATE", 0, service.Rate); err != nil {
		return config, err
	}
	config.Latency, err = service.EnvOr("PAYMENT_LATENCY", 0, time.ParseDuration)
	return config, err
}
