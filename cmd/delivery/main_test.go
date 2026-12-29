package main

import (
	"crypto/rand"
	"testing"
	"time"
)

func TestConfigure(t *testing.T) {
	for name, value := range map[string]string{
		"DATABASE_URL":  "postgres://delivery@postgres/delivery",
		"KAFKA_BROKERS": "kafka:19092",
		"REDIS_URL":     "redis://:secret@redis:6379",
		"JWT_SECRET":    rand.Text() + rand.Text(),
		"GRPC_ADDR":     ":9090",
	} {
		t.Setenv(name, value)
	}
	c, err := configure()
	if err != nil || c.maxSpeed != 150 || c.timeouts.Search != 2*time.Minute || c.timeouts.Pickup != 15*time.Minute {
		t.Fatalf("got %+v, %v", c, err)
	}

	t.Setenv("MAX_DRIVER_SPEED_KMH", "1800")
	t.Setenv("DRIVER_SEARCH_TIMEOUT", "3s")
	t.Setenv("PICKUP_TIMEOUT", "1m")
	c, err = configure()
	if err != nil || c.maxSpeed != 1800 || c.timeouts.Search != 3*time.Second || c.timeouts.Pickup != time.Minute {
		t.Fatalf("got %+v, %v", c, err)
	}

	for name, value := range map[string]string{
		"MAX_DRIVER_SPEED_KMH":  "0",
		"DRIVER_SEARCH_TIMEOUT": "-1s",
		"PICKUP_TIMEOUT":        "soon",
		"REDIS_URL":             "",
		"GRPC_ADDR":             "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if _, err := configure(); err == nil {
				t.Fatalf("%s=%q was accepted", name, value)
			}
		})
	}
}
