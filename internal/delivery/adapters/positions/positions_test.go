package positions_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery/adapters/positions"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

var (
	now    = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	center = domain.Location{Latitude: -23.55, Longitude: -46.63}
)

type fixture struct {
	t      *testing.T
	client *goredis.Client
	index  *positions.Index
}

func newFixture(t *testing.T) *fixture {
	client := testenv.SharedRedis(t).Client(t)
	return &fixture{t: t, client: client, index: positions.NewIndex(client)}
}

// position is to the north of the center.
func position(kilometers float64, recordedAt time.Time) domain.Position {
	return domain.Position{
		Location:   domain.Location{Latitude: center.Latitude + kilometers/111.2, Longitude: center.Longitude},
		RecordedAt: recordedAt,
	}
}

func (f *fixture) store(update app.Update) domain.Position {
	f.t.Helper()
	last, err := f.index.Store(f.t.Context(), update)
	if err != nil {
		f.t.Fatal(err)
	}
	return last
}

// put places a free driver, wherever they were before.
func (f *fixture) put(driver string, kilometers float64, recordedAt time.Time) {
	f.t.Helper()
	update := app.Update{DriverID: driver, Position: position(kilometers, recordedAt), Available: true}
	if update.Last = f.store(update); update.Last.Same(update.Position) {
		return
	}
	if !f.store(update).Same(update.Position) {
		f.t.Fatalf("%s is already in a later position", driver)
	}
}

func (f *fixture) assertNearest(want ...string) {
	f.t.Helper()
	got, err := f.index.Nearest(f.t.Context(), center, now)
	if err != nil || !slices.Equal(got, want) {
		f.t.Fatalf("got %v, %v, want %v", got, err, want)
	}
}

func (f *fixture) indexed() []string {
	f.t.Helper()
	members, err := f.client.ZRange(f.t.Context(), "drivers:available", 0, -1).Result()
	if err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(members)
	return members
}

func TestNearestDriversComeFirst(t *testing.T) {
	f := newFixture(t)
	f.assertNearest()
	f.put("far", 9.9, now)
	f.put("too far", 10.1, now)
	f.put("near", 0.1, now)
	f.put("middle", 5, now)
	f.assertNearest("near", "middle", "far")

	f.put("near", 7, now.Add(time.Millisecond)) // moved
	f.assertNearest("middle", "near", "far")

	if err := f.index.Remove(t.Context(), "middle", "far", "unknown"); err != nil {
		t.Fatal(err)
	}
	f.assertNearest("near")
}

func TestOldPositionIsNotUsed(t *testing.T) {
	f := newFixture(t)
	f.put("recent", 2, now.Add(-15*time.Second))
	f.put("old", 1, now.Add(-15*time.Second-time.Millisecond))
	f.assertNearest("recent")
	// The connection may come back.
	if got := f.indexed(); !slices.Equal(got, []string{"old", "recent"}) {
		t.Errorf("indexed %v", got)
	}
}

func TestDriversWhoWentHomeDoNotHideTheOthers(t *testing.T) {
	f := newFixture(t)
	for i := range 50 { // more than one search returns
		driver := fmt.Sprint("gone-", i)
		f.put(driver, 1, now)
		if ttl := f.client.TTL(t.Context(), "driver:"+driver).Val(); ttl <= 0 || ttl > time.Minute {
			t.Fatalf("position expires in %s", ttl)
		}
		if err := f.client.Del(t.Context(), "driver:"+driver).Err(); err != nil { // expired
			t.Fatal(err)
		}
	}
	f.put("ana", 2, now)
	f.assertNearest("ana")
	if got := f.indexed(); !slices.Equal(got, []string{"ana"}) {
		t.Errorf("indexed %v", got)
	}
}

// Redis refuses points so close to the poles, and that is not an outage.
func TestNobodyIsNearThePole(t *testing.T) {
	f := newFixture(t)
	got, err := f.index.Nearest(t.Context(), domain.Location{Latitude: 90}, now)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestPositionIsStoredOnlyIfTheLastOneIsKnownAndOlder(t *testing.T) {
	f := newFixture(t)
	first, second, third := position(1, now), position(2, now.Add(time.Second)), position(3, now.Add(2*time.Second))
	for _, step := range []struct {
		name           string
		last, new, now domain.Position
	}{
		{"first", domain.Position{}, first, first},
		{"last one unknown", domain.Position{}, second, first},
		{"last one known", first, second, second},
		{"last one outdated", first, third, second},
		{"older", second, first, second},
		{"repeated", second, second, second},
	} {
		if got := f.store(app.Update{DriverID: "ana", Last: step.last, Position: step.new}); !got.Same(step.now) {
			t.Fatalf("%s: the last position is %v, want %v", step.name, got, step.now)
		}
	}
	f.assertNearest() // she is busy

	// After Redis is erased, or after a minute, any position is the first one.
	if err := f.client.FlushAll(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	if got := f.store(app.Update{DriverID: "ana", Last: second, Position: third}); !got.Same(third) {
		t.Fatalf("the last position is %v, want %v", got, third)
	}
}

func TestPositionOfAnOrderIsPublished(t *testing.T) {
	f := newFixture(t)
	orderID := uuid.New()
	key := "location:" + orderID.String()
	channel := f.client.Subscribe(t.Context(), key)
	defer func() { _ = channel.Close() }()
	if _, err := channel.Receive(t.Context()); err != nil { // subscribed
		t.Fatal(err)
	}

	want := position(1, now)
	f.store(app.Update{DriverID: "ana", Position: want, OrderID: orderID})
	f.store(app.Update{DriverID: "ana", Position: position(2, now.Add(-time.Second)), OrderID: orderID}) // refused
	message, err := channel.ReceiveMessage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.client.Get(t.Context(), key).Result()
	if err != nil || stored != message.Payload {
		t.Errorf("stored %q, %v, and published %q", stored, err, message.Payload)
	}
	if ttl := f.client.TTL(t.Context(), key).Val(); ttl <= 0 || ttl > time.Minute {
		t.Errorf("expires in %s", ttl)
	}
	var got deliveryv1.OrderLocation
	if err := proto.Unmarshal([]byte(stored), &got); err != nil {
		t.Fatal(err)
	}
	if got.GetLocation().GetLatitude() != want.Location.Latitude || got.GetLocation().GetLongitude() != want.Location.Longitude ||
		!got.GetRecordedAt().AsTime().Equal(now) {
		t.Errorf("got %v", &got)
	}
	f.assertNearest()
}
