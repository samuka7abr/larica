package positions_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/realtime/adapters/positions"
	"github.com/samuka7abr/larica/internal/realtime/domain"
)

const patience = 30 * time.Second

var at = time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)

func start(t *testing.T) (*positions.Hub, *goredis.Client) {
	t.Helper()
	server := testenv.SharedRedis(t)
	hub := positions.NewHub(server.Client(t))
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = hub.Run(ctx) }()
	t.Cleanup(func() { stop(); <-stopped })
	return hub, server.Client(t)
}

func message(t *testing.T, latitude float64, seconds int) []byte {
	t.Helper()
	return encode(t, &deliveryv1.OrderLocation{
		Location:   &commonv1.GeoPoint{Latitude: latitude, Longitude: 2},
		RecordedAt: timestamppb.New(at.Add(time.Duration(seconds) * time.Second)),
	})
}

func encode(t *testing.T, location *deliveryv1.OrderLocation) []byte {
	t.Helper()
	value, err := proto.Marshal(location)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// publish does what Delivery does on each ping.
func publish(t *testing.T, redis *goredis.Client, id uuid.UUID, value []byte) {
	t.Helper()
	key := "location:" + id.String()
	if err := redis.Set(t.Context(), key, value, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if err := redis.Publish(t.Context(), key, value).Err(); err != nil {
		t.Fatal(err)
	}
}

// send publishes without storing. The hub reads the stored position when the
// subscription is confirmed, and that read would deliver it a second time.
func send(t *testing.T, redis *goredis.Client, id uuid.UUID, value []byte) {
	t.Helper()
	if err := redis.Publish(t.Context(), "location:"+id.String(), value).Err(); err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, follower *positions.Follower, latitude float64) domain.Position {
	t.Helper()
	select {
	case got := <-follower.Positions():
		if got.Latitude != latitude {
			t.Fatalf("got latitude %v, want %v", got.Latitude, latitude)
		}
		return got
	case <-time.After(patience):
		t.Fatalf("latitude %v did not arrive", latitude)
		return domain.Position{}
	}
}

func subscribers(t *testing.T, redis *goredis.Client, id uuid.UUID, want int64) {
	t.Helper()
	channel := "location:" + id.String()
	testenv.Eventually(t, patience, func() error {
		got, err := redis.PubSubNumSub(t.Context(), channel).Result()
		if err != nil || got[channel] != want {
			return fmt.Errorf("%d subscribers, want %d: %w", got[channel], want, err)
		}
		return nil
	})
}

func TestOneSubscriptionWhileThereAreFollowers(t *testing.T) {
	hub, redis := start(t)
	id := uuid.New()
	subscribers(t, redis, id, 0)
	first, second := hub.Follow(id), hub.Follow(id)
	subscribers(t, redis, id, 1)
	send(t, redis, id, message(t, 1, 1))
	if got := expect(t, first, 1); !got.Live || !got.RecordedAt.Equal(at.Add(time.Second)) || got.Longitude != 2 {
		t.Errorf("got %+v", got)
	}
	expect(t, second, 1)
	first.Close()
	send(t, redis, id, message(t, 3, 2))
	expect(t, second, 3)
	second.Close()
	subscribers(t, redis, id, 0)
}

func TestLastPositionIsRead(t *testing.T) {
	hub, redis := start(t)
	id := uuid.New()
	if err := redis.Set(t.Context(), "location:"+id.String(), message(t, 1, 1), time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	first := hub.Follow(id) // read when the subscription is confirmed
	defer first.Close()
	if expect(t, first, 1).Live {
		t.Error("a stored position is not live")
	}
	second := hub.Follow(id) // the subscription exists, so it has to ask
	defer second.Close()
	second.Refresh()
	expect(t, second, 1)
}

func TestSlowFollowerHasOnlyTheNewest(t *testing.T) {
	hub, redis := start(t)
	id := uuid.New()
	slow, fast := hub.Follow(id), hub.Follow(id)
	defer slow.Close()
	subscribers(t, redis, id, 1)
	for i := 1; i <= 5; i++ {
		publish(t, redis, id, message(t, float64(i), i))
		for (<-fast.Positions()).Latitude != float64(i) { // the first ones may be read twice
		}
	}
	// The last one may still be on its way to the slow follower. Close takes the
	// lock that a delivery holds, so it returns after the delivery ended.
	fast.Close()
	expect(t, slow, 5)
}

func TestInvalidPositionsAreCounted(t *testing.T) {
	hub, redis := start(t)
	id := uuid.New()
	follower := hub.Follow(id)
	defer follower.Close()
	subscribers(t, redis, id, 1)
	rejected := func() float64 { return testenv.Metric(t, "larica_tracking_invalid_positions_total", nil) }
	before := rejected()
	now := timestamppb.New(at)
	invalid := [][]byte{
		[]byte("not protobuf"),
		encode(t, &deliveryv1.OrderLocation{RecordedAt: now}),
		encode(t, &deliveryv1.OrderLocation{Location: &commonv1.GeoPoint{Latitude: 1, Longitude: 2}}),
		encode(t, &deliveryv1.OrderLocation{Location: &commonv1.GeoPoint{Latitude: 91}, RecordedAt: now}),
		encode(t, &deliveryv1.OrderLocation{Location: &commonv1.GeoPoint{Longitude: -181}, RecordedAt: now}),
	}
	for _, value := range invalid {
		if err := redis.Publish(t.Context(), "location:"+id.String(), value).Err(); err != nil {
			t.Fatal(err)
		}
	}
	publish(t, redis, id, message(t, 7, 1))
	expect(t, follower, 7) // and nothing before it
	if got := rejected() - before; got < float64(len(invalid)) {
		t.Errorf("%v counted, want %d", got, len(invalid))
	}
}
