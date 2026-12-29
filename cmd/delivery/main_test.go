package main

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/delivery"
)

func TestConfigure(t *testing.T) {
	for _, name := range []string{"GRPC_ADDR", "DATABASE_URL", "KAFKA_BROKERS", "REDIS_URL"} {
		t.Setenv(name, "set")
	}
	t.Setenv("JWT_SECRET", rand.Text()+rand.Text())
	c, err := configure()
	want := delivery.Timeouts{Search: 2 * time.Minute, Pickup: 15 * time.Minute}
	if err != nil || c.timeouts != want || c.maxSpeed != delivery.DefaultMaxSpeed {
		t.Fatalf("got %+v, %v", c, err)
	}

	t.Setenv("DRIVER_SEARCH_TIMEOUT", "5s")
	t.Setenv("PICKUP_TIMEOUT", "1m")
	t.Setenv("MAX_DRIVER_SPEED_KMH", "1000")
	c, err = configure()
	want = delivery.Timeouts{Search: 5 * time.Second, Pickup: time.Minute}
	if err != nil || c.timeouts != want || c.maxSpeed != 1000 {
		t.Fatalf("got %+v, %v", c, err)
	}

	// Each of these would leave every ping or every delivery useless.
	for name, values := range map[string][]string{
		"MAX_DRIVER_SPEED_KMH":  {"0", "-1", "NaN", "fast"},
		"DRIVER_SEARCH_TIMEOUT": {"0s", "-1s", "2"},
		"PICKUP_TIMEOUT":        {"0s", "-1s"},
		"REDIS_URL":             {""},
	} {
		for _, value := range values {
			t.Run(name+"="+value, func(t *testing.T) {
				t.Setenv(name, value)
				if _, err := configure(); err == nil {
					t.Error("accepted")
				}
			})
		}
	}
}
