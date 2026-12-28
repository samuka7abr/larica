// Command restaurant runs the stub of the Restaurant service.
package main

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
	"github.com/samuka7abr/larica/internal/restaurant"
)

func main() { service.Main("restaurant", run) }

func run(ctx context.Context, ready func()) error {
	rejectRate, err := service.EnvOr("RESTAURANT_REJECT_RATE", 0, service.Rate)
	if err != nil {
		return err
	}
	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	return worker.RunFromEnv(ctx, ready, "restaurant", worker.Migrate, restaurant.Route(rejectRate, newID, time.Now))
}
