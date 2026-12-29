// Command simulator plays the drivers of the local environment.
package main

import (
	"context"
	"strconv"
	"time"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/simulator"
	"github.com/samuka7abr/larica/internal/simulator/routes"
)

func main() { service.Main("simulator", run) }

func run(ctx context.Context, ready func()) error {
	config, err := configure()
	if err != nil {
		return err
	}
	return simulator.Run(ctx, config, ready)
}

func configure() (simulator.Config, error) {
	config := simulator.Config{Now: time.Now}
	var err error
	if config.Address, err = service.Env("DELIVERY_GRPC_ADDR"); err != nil {
		return config, err
	}
	secret, err := service.Env("JWT_SECRET")
	if err != nil {
		return config, err
	}
	if config.Tokens, err = auth.NewTokens(secret, auth.Driver, time.Now); err != nil {
		return config, err
	}
	if config.Routes, err = routes.Load(); err != nil {
		return config, err
	}
	if config.Drivers, err = service.EnvOr("SIM_DRIVERS", 10, strconv.Atoi); err != nil {
		return config, err
	}
	if config.Speedup, err = service.EnvOr("SIM_SPEEDUP", 1, service.Rate); err != nil {
		return config, err
	}
	if config.Interval, err = service.EnvOr("SIM_PING_INTERVAL", 4*time.Second, time.ParseDuration); err != nil {
		return config, err
	}
	config.Seed, err = service.EnvOr("SIM_SEED", 1, func(text string) (uint64, error) {
		return strconv.ParseUint(text, 10, 64)
	})
	return config, err
}
