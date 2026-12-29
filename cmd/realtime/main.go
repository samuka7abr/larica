// Command realtime shows customers their orders as they change.
package main

import (
	"context"
	"os"
	"time"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/realtime"
	"github.com/samuka7abr/larica/internal/realtime/events"
	"github.com/samuka7abr/larica/internal/realtime/httpapi"
)

const name = "realtime"

func main() { service.Main(name, run) }

type config struct {
	address, brokers, secret string
	mapTileURL               string // empty for a map without background
}

func run(ctx context.Context, ready func()) (err error) {
	var c config
	if c.address, err = service.Env("HTTP_ADDR"); err != nil {
		return err
	}
	if c.brokers, err = service.Env("KAFKA_BROKERS"); err != nil {
		return err
	}
	if c.secret, err = service.Env("JWT_SECRET"); err != nil {
		return err
	}
	var set bool
	if c.mapTileURL, set = os.LookupEnv("MAP_TILE_URL"); !set {
		c.mapTileURL = httpapi.DefaultMapTileURL
	}
	return serve(ctx, c, ready)
}

// serve opens the port only when it knows the current orders. Before that, an
// order that exists would look like one that does not.
func serve(ctx context.Context, c config, ready func()) error {
	tokens, err := auth.NewTokens(c.secret, auth.Customer, time.Now)
	if err != nil {
		return err
	}
	page, err := httpapi.Page(c.mapTileURL)
	if err != nil {
		return err
	}
	orders := realtime.NewOrders(time.Now)
	reader, err := consumer.NewReader(c.brokers, name, time.Now().Add(-realtime.Window), events.Views(orders)...)
	if err != nil {
		return err
	}
	defer reader.Close()

	caughtUp := make(chan struct{})
	return service.RunAll(ctx,
		orders.RunCleanup,
		func(ctx context.Context) error { return reader.Run(ctx, func() { close(caughtUp) }) },
		func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-caughtUp:
			}
			handler := httpapi.New(ctx, orders, tokens, time.Now, httpapi.DefaultTiming, httpapi.WithPage(page))
			return service.ServeHTTP(ctx, c.address, handler, ready)
		},
	)
}
