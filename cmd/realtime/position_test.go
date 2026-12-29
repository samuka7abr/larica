package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestRedisDownKeepsTheStatusAndThePositionComesBack(t *testing.T) {
	t.Parallel()
	redis, err := testenv.StartRedis(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = redis.Terminate(context.Background()) })
	if err := redis.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	kafka := newBroker(t, testenv.SharedKafka(t))
	orderID, alice := uuid.NewString(), token(t, auth.Customer, "alice", time.Hour)
	kafka.advance(orderID, "", "driver_assigned")
	gateway := startInstanceWith(t, kafka.address, redis.URL())
	client := gateway.follow(orderID, alice)
	client.expect("driver_assigned")
	kafka.advance(orderID, "driver_assigned", "picked_up")
	client.expect("picked_up")

	if err := redis.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Delivery publishes on each ping, until the gateway is subscribed again.
	publisher := redis.Client(t)
	ping := func() {
		value := encode(t, &deliveryv1.OrderLocation{
			Location: &commonv1.GeoPoint{Latitude: 1, Longitude: 2}, RecordedAt: timestamppb.Now(),
		})
		testenv.Eventually(t, patience, func() error {
			subscribers, err := publisher.Publish(t.Context(), "location:"+orderID, value).Result()
			if err != nil || subscribers == 0 {
				return fmt.Errorf("%d subscribers: %w", subscribers, err)
			}
			return nil
		})
	}
	ping()
	// The data of a position has no ID: it comes with the one of the last status.
	if data := client.expect("picked_up"); !strings.HasPrefix(data, `{"latitude":1,"longitude":2,"recorded_at":`) {
		t.Errorf("got %s", data)
	}

	// Another instance, resumed where the first one left, sends only what is new.
	kafka.driverNearby(orderID)
	client.expect("picked_up+nearby")
	other := startInstanceWith(t, kafka.address, redis.URL()).resume(orderID, alice, "picked_up")
	other.expect("picked_up+nearby")
}
