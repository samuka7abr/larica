package main

import (
	"crypto/rand"
	"testing"
	"time"
)

func TestConfigure(t *testing.T) {
	t.Setenv("DELIVERY_GRPC_ADDR", "delivery:9000")
	t.Setenv("JWT_SECRET", rand.Text()+rand.Text())
	config, err := configure()
	if err != nil || config.Drivers != 10 || config.Speedup != 1 || config.Interval != 4*time.Second {
		t.Fatalf("got %+v, %v", config, err)
	}

	t.Setenv("SIM_DRIVERS", "0")
	t.Setenv("SIM_SPEEDUP", "20")
	t.Setenv("SIM_PING_INTERVAL", "1s")
	config, err = configure()
	if err != nil || config.Drivers != 0 || config.Speedup != 20 || config.Interval != time.Second {
		t.Fatalf("got %+v, %v", config, err)
	}

	t.Setenv("SIM_DRIVERS", "many")
	if _, err := configure(); err == nil {
		t.Fatal("accepted")
	}
}
