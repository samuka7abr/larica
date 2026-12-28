// Command delivery runs the stub of the Delivery service.
package main

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
)

func main() { service.Main("delivery", run) }

func run(ctx context.Context, ready func()) error {
	failureRate, err := service.EnvOr("DELIVERY_FAILURE_RATE", 0, service.Rate)
	if err != nil {
		return err
	}
	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	return worker.RunFromEnv(ctx, ready, "delivery", worker.Migrate, delivery.Route(failureRate, newID, time.Now))
}
