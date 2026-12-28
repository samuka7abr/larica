// Package simulator plays the drivers: each one sends its position, follows the
// recorded routes and confirms what it picked up and delivered.
package simulator

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/simulator/routes"
)

const (
	// speed is that of a motorcycle in town, 30 km/h, before the speedup.
	speed = 30 / 3.6
	// A proxy on the way usually limits a connection to 100 calls at a time, and
	// each open stream is one. The other half is for the confirmations.
	streamsPerConnection = 50
)

var (
	connectedGauge = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "larica_simulator_drivers_connected",
		Help: "Drivers with an open stream.",
	})
	pingsCounter = promauto.NewCounter(prometheus.CounterOpts{
		Name: "larica_simulator_pings_total",
		Help: "Positions sent.",
	})
	confirmationsCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_simulator_confirmations_total",
		Help: "Calls to confirm a pickup or a delivery, by gRPC code.",
	}, []string{"call", "code"})
)

// Issuer signs the tokens of the drivers.
type Issuer interface {
	Issue(subject string, ttl time.Duration) (string, error)
}

// Config says how many drivers there are and how they behave.
type Config struct {
	Address string // of the gRPC port of Delivery
	Tokens  Issuer
	Routes  routes.File
	Drivers int
	// Speedup makes the drivers move faster than real ones.
	Speedup float64
	// Interval is the time between the pings of a driver.
	Interval time.Duration
	Now      func() time.Time
	Seed     uint64
}

func (c Config) validate() error {
	switch {
	case c.Drivers < 0:
		return errors.New("the number of drivers cannot be negative")
	case c.Speedup <= 0:
		return errors.New("the speedup must be positive")
	case c.Interval <= 0:
		return errors.New("the interval must be positive")
	}
	return nil
}

// Run drives until ctx is done. It calls ready once the drivers have started,
// which does not mean that Delivery answers.
func Run(ctx context.Context, config Config, ready func()) error {
	if err := config.validate(); err != nil {
		return err
	}
	random := rand.New(rand.NewPCG(config.Seed, 0)) //nolint:gosec // the same seed repeats the run
	var drivers sync.WaitGroup
	var connections []*grpc.ClientConn
	defer func() {
		drivers.Wait()
		for _, connection := range connections {
			_ = connection.Close()
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // runs before the wait

	for i := range config.Drivers {
		if i%streamsPerConnection == 0 {
			// Streams are spread over the instances behind the name.
			connection, err := grpc.NewClient(config.Address,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithDefaultServiceConfig(`{"loadBalancingConfig":[{"round_robin":{}}]}`))
			if err != nil {
				return fmt.Errorf("connect to %s: %w", config.Address, err)
			}
			connections = append(connections, connection)
		}
		// Each driver starts at one of the customer points, near the restaurants.
		home := config.Routes.Customers[random.IntN(len(config.Routes.Customers))].Point
		w := &worker{
			driver: &driver{
				id: fmt.Sprintf("sim-driver-%04d", i+1), routes: config.Routes,
				speed: speed * config.Speedup, path: []routes.Point{home}, since: config.Now(),
			},
			config: config,
			client: deliveryv1.NewDriverServiceClient(connections[len(connections)-1]),
			next:   config.Now().Add(time.Duration(random.Int64N(int64(config.Interval)))),
		}
		drivers.Go(func() { w.run(ctx) })
	}
	ready()
	<-ctx.Done()
	return nil
}
