// Command restaurant runs the Restaurant service: the menus over HTTP and gRPC,
// and the orders that the restaurants have to answer.
package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/cors"
	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/rpc"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/worker"
	"github.com/samuka7abr/larica/internal/restaurant/app"
	"github.com/samuka7abr/larica/internal/restaurant/events"
	"github.com/samuka7abr/larica/internal/restaurant/grpcapi"
	"github.com/samuka7abr/larica/internal/restaurant/httpapi"
	restaurantpg "github.com/samuka7abr/larica/internal/restaurant/postgres"
)

func main() { service.Main("restaurant", run) }

// connections is the least the pool of the database can grow to.
const connections = 12

type config struct {
	httpAddress, grpcAddress, database, brokers, secret string

	autoAnswer bool
	autoDelay  time.Duration
	rejectRate float64
}

func configure() (config, error) {
	var c config
	var err error
	for name, value := range map[string]*string{
		"HTTP_ADDR": &c.httpAddress, "GRPC_ADDR": &c.grpcAddress, "DATABASE_URL": &c.database,
		"KAFKA_BROKERS": &c.brokers, "JWT_SECRET": &c.secret,
	} {
		if *value, err = service.Env(name); err != nil {
			return c, err
		}
	}
	if c.autoAnswer, err = service.EnvOr("RESTAURANT_AUTO_ANSWER", false, strconv.ParseBool); err != nil {
		return c, err
	}
	if c.autoDelay, err = service.EnvOr("RESTAURANT_AUTO_DELAY", 0, delay); err != nil {
		return c, err
	}
	c.rejectRate, err = service.EnvOr("RESTAURANT_REJECT_RATE", 0, service.Rate)
	return c, err
}

func delay(text string) (time.Duration, error) {
	value, err := time.ParseDuration(text)
	if err == nil && value < 0 {
		err = errors.New("must not be negative")
	}
	return value, err
}

func run(ctx context.Context, ready func()) error {
	c, err := configure()
	if err != nil {
		return err
	}
	owners, err := auth.NewTokens(c.secret, auth.Restaurant, time.Now)
	if err != nil {
		return err
	}
	services, err := auth.NewTokens(c.secret, auth.Service, time.Now)
	if err != nil {
		return err
	}
	// The page reads the menus from another origin.
	allowPage, err := cors.New(os.Getenv("WEB_ORIGIN"))
	if err != nil {
		return err
	}
	// The consumer, the automatic answer and the quotes of Order ask at once:
	// with the default of 4 connections they queue.
	pool, err := postgres.Open(ctx, c.database, postgres.AtLeast(connections))
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := restaurantpg.Migrate(ctx, pool); err != nil {
		return err
	}

	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	store := restaurantpg.NewStore(pool)
	menu := app.NewMenu(store)
	approvals := app.NewApprovals(pool, store, events.Encode, newID, time.Now)
	// Ready once both APIs accept connections.
	var listening atomic.Int32
	listens := func() {
		if listening.Add(1) == 2 {
			ready()
		}
	}
	route := events.Route(approvals)
	var autoAnswer *app.AutoAnswer
	if c.autoAnswer {
		autoAnswer = app.NewAutoAnswer(approvals, c.autoDelay, c.rejectRate)
		route = route.AfterCommit(autoAnswer.Wake)
	}
	tasks := []func(context.Context) error{
		func(ctx context.Context) error {
			return worker.Run(ctx, c.brokers, "restaurant", pool, route)
		},
		func(ctx context.Context) error {
			return rpc.Serve(ctx, c.grpcAddress, services, grpcapi.Register(menu), listens)
		},
		func(ctx context.Context) error {
			return service.ServeHTTP(ctx, c.httpAddress, allowPage(httpapi.New(menu, approvals, owners)), listens)
		},
	}
	if autoAnswer != nil {
		tasks = append(tasks, autoAnswer.Run)
	}
	return service.RunAll(ctx, tasks...)
}
