package httpapi_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/testenv"
	"github.com/samuka7abr/larica/internal/realtime/adapters/httpapi"
	"github.com/samuka7abr/larica/internal/realtime/adapters/positions"
)

type tracked struct {
	*gateway
	redis  *goredis.Client
	server *httptest.Server
}

// newTracked is a gateway with positions, its order already picked up if wanted.
func newTracked(t *testing.T, timing httpapi.Timing, pickedUp bool) *tracked {
	t.Helper()
	redis := testenv.SharedRedis(t)
	hub := positions.NewHub(redis.Client(t))
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = hub.Run(ctx) }()
	t.Cleanup(func() { stop(); <-stopped })

	g := newGatewayWith(t, timing, hub)
	if pickedUp {
		g.change("awaiting_restaurant", "picked_up", "")
	}
	server := httptest.NewServer(g.handler)
	t.Cleanup(server.Close)
	return &tracked{gateway: g, redis: redis.Client(t), server: server}
}

func (g *tracked) key() string { return "location:" + g.id.String() }

// ping does what Delivery does with a ping: store and publish.
func (g *tracked) ping(latitude int, recordedAt time.Time) {
	g.t.Helper()
	if err := g.redis.Set(g.t.Context(), g.key(), g.value(latitude, recordedAt), time.Minute).Err(); err != nil {
		g.t.Fatal(err)
	}
	g.publish(latitude, recordedAt)
}

// publish sends a position without storing it, so that no read of the hub can
// deliver it as a stored one.
func (g *tracked) publish(latitude int, recordedAt time.Time) {
	g.t.Helper()
	if err := g.redis.Publish(g.t.Context(), g.key(), g.value(latitude, recordedAt)).Err(); err != nil {
		g.t.Fatal(err)
	}
}

func (g *tracked) value(latitude int, recordedAt time.Time) []byte {
	g.t.Helper()
	value, err := proto.Marshal(&deliveryv1.OrderLocation{
		Location:   &commonv1.GeoPoint{Latitude: float64(latitude), Longitude: 2},
		RecordedAt: timestamppb.New(recordedAt),
	})
	if err != nil {
		g.t.Fatal(err)
	}
	return value
}

func (g *tracked) subscribed() {
	g.t.Helper()
	testenv.Eventually(g.t, patience, func() error {
		got, err := g.redis.PubSubNumSub(g.t.Context(), g.key()).Result()
		if err != nil || got[g.key()] != 1 {
			return fmt.Errorf("%v subscribers: %w", got, err)
		}
		return nil
	})
}

// reader turns a stream into lines like "status picked_up" and "location 3".
type reader struct {
	t     *testing.T
	lines *bufio.Scanner
}

func (g *tracked) open(lastEventID string) *reader {
	g.t.Helper()
	request := g.request(g.server.URL)
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		g.t.Fatal(err)
	}
	g.t.Cleanup(func() { _ = response.Body.Close() })
	return &reader{g.t, bufio.NewScanner(response.Body)}
}

// next returns "" at the end of the stream and ":" for a comment.
func (r *reader) next() string {
	r.t.Helper()
	var name, id string
	for r.lines.Scan() {
		line := r.lines.Text()
		if strings.HasPrefix(line, ":") {
			return ":"
		}
		if value, ok := strings.CutPrefix(line, "event: "); ok {
			name = value
		}
		if value, ok := strings.CutPrefix(line, "id: "); ok {
			id = value
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if name != "location" {
				return name + " " + id
			}
			latitude, _, _ := strings.Cut(strings.TrimPrefix(data, `{"latitude":`), ",")
			if _, err := strconv.Atoi(latitude); err != nil || id != "" {
				r.t.Fatalf("location with id %q and data %s", id, data)
			}
			return "location " + latitude
		}
	}
	return ""
}

// expect skips the comments.
func (r *reader) expect(events ...string) {
	r.t.Helper()
	for _, want := range events {
		got := r.next()
		for got == ":" {
			got = r.next()
		}
		if got != want {
			r.t.Fatalf("got %q, want %q", got, want)
		}
	}
}

// silent reads some comments, which gives the server the chance to send what it
// should not, and fails if anything else comes.
func (r *reader) silent() {
	r.t.Helper()
	for range 5 {
		if got := r.next(); got != ":" {
			r.t.Fatalf("got %q, want nothing", got)
		}
	}
}

var quickly = httpapi.Timing{KeepAlive: 20 * time.Millisecond, WriteTimeout: patience}

func TestLastPositionArrivesOnConnection(t *testing.T) {
	g := newTracked(t, httpapi.DefaultTiming, true)
	g.ping(1, time.Now())
	observed := func() float64 { return testenv.Metric(t, "larica_location_latency_seconds", nil) }
	before := observed()
	client := g.open("")
	client.expect("status picked_up", "location 1")
	g.subscribed()
	if observed() != before {
		t.Error("a stored position counted as latency")
	}
	g.publish(3, time.Now().Add(time.Second))
	client.expect("location 3")
	testenv.Eventually(t, patience, func() error {
		if got := observed() - before; got != 1 {
			return fmt.Errorf("%v observations", got)
		}
		return nil
	})
}

func TestPositionOnlyBetweenPickupAndDelivery(t *testing.T) {
	g := newTracked(t, quickly, false)
	g.ping(1, time.Now())
	client := g.open("")
	client.expect("status awaiting_restaurant")
	g.subscribed()
	g.ping(2, time.Now())
	client.silent()

	g.change("awaiting_restaurant", "picked_up", "")
	client.expect("status picked_up", "location 2")

	g.change("picked_up", "delivered", "")
	g.ping(3, time.Now())
	client.expect("status delivered", "")
	after := g.open("") // the key is still there
	after.expect("status delivered", "")
}

func TestClientThatStopsReadingGetsOnlyTheNewestPosition(t *testing.T) {
	g := newTracked(t, httpapi.Timing{KeepAlive: time.Hour, WriteTimeout: time.Hour}, true)
	stalled := g.connectWithoutReading()
	other := g.open("")
	other.expect("status picked_up")
	g.subscribed()
	start := time.Now()
	for i := 1; i <= 5; i++ {
		g.ping(i, start.Add(time.Duration(i)*time.Millisecond))
		other.expect("location " + strconv.Itoa(i))
	}

	back := stalled()
	back.expect("status picked_up", "location 5")
	g.change("picked_up", "delivered", "")
	back.expect("status delivered", "")
}

func TestResumeSendsOnlyWhatChanged(t *testing.T) {
	g := newTracked(t, quickly, true)
	for _, id := range []string{"picked_up", "picked_up+nearby"} {
		g.open(id).silent()
	}
	g.open("driver_assigned").expect("status picked_up")
	for _, unknown := range []string{"picked_up+else", "delivering", "delivered+nearby", "+nearby"} {
		g.open(unknown).expect("status picked_up")
	}

	g.ping(1, time.Now())
	resumed := g.open("picked_up")
	resumed.expect("location 1") // the positions have no ID, so they always come
	g.orders.DriverNearby(g.id, at)
	resumed.expect("nearby picked_up+nearby")
	g.open("picked_up").expect("nearby picked_up+nearby")
}

func TestResumeFromAnInstanceThatIsBehind(t *testing.T) {
	g := newTracked(t, quickly, false)
	// The client saw the warning elsewhere, this instance has not caught up.
	client := g.open("picked_up+nearby")
	client.silent()
	g.change("awaiting_restaurant", "preparing", "")
	client.silent()
	g.change("preparing", "picked_up", "")
	g.orders.DriverNearby(g.id, at)
	client.silent() // no second warning, and no step back
	g.change("picked_up", "delivered", "")
	client.expect("status delivered", "")
}
