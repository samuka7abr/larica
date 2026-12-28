package positions_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/positions"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

var (
	now    = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	center = delivery.Location{Latitude: -23.55, Longitude: -46.63}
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

// put places a driver to the north of the center.
func (f *fixture) put(driver string, kilometers float64, recordedAt time.Time) {
	f.t.Helper()
	position := delivery.Location{Latitude: center.Latitude + kilometers/111.2, Longitude: center.Longitude}
	if err := f.index.Put(f.t.Context(), driver, position, recordedAt); err != nil {
		f.t.Fatal(err)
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

	f.put("near", 7, now) // moved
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
	got, err := f.index.Nearest(t.Context(), delivery.Location{Latitude: 90}, now)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}
