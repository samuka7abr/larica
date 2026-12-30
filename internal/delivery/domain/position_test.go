package domain_test

import (
	"math"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/delivery/domain"
)

func TestDistance(t *testing.T) {
	saoPaulo, rio := domain.Location{Latitude: -23.5505, Longitude: -46.6333}, domain.Location{Latitude: -22.9068, Longitude: -43.1729}
	for name, test := range map[string]struct {
		from, to        domain.Location
		want, tolerance float64
	}{
		"same point":          {saoPaulo, saoPaulo, 0, 0},
		"between cities":      {saoPaulo, rio, 360_750, 500},
		"a block to the east": {saoPaulo, domain.Location{Latitude: -23.5505, Longitude: -46.6323}, 101.9, .1},
		"across the date line": {
			domain.Location{Longitude: 179.999}, domain.Location{Longitude: -179.999}, 222.4, .1,
		},
		"other side of the world": {
			domain.Location{Latitude: 90}, domain.Location{Latitude: -90}, math.Pi * 6_371_000, 1,
		},
	} {
		for _, got := range []float64{test.from.DistanceTo(test.to), test.to.DistanceTo(test.from)} {
			if math.Abs(got-test.want) > test.tolerance {
				t.Errorf("%s: got %.1f m, want %.1f m", name, got, test.want)
			}
		}
	}
}

// at returns a position some meters to the north of the start.
func at(meters float64, after time.Duration) domain.Position {
	return domain.Position{
		Location:   domain.Location{Latitude: -23.55 + meters/111_195, Longitude: -46.63},
		RecordedAt: start.Add(after),
	}
}

func TestPingsThatCannotBeTrue(t *testing.T) {
	filter := domain.PingFilter{MaxSpeed: 150}
	nowhere, never := at(0, 0), at(0, 0)
	nowhere.Location.Latitude = math.NaN()
	never.RecordedAt = time.Time{}
	for name, test := range map[string]struct {
		last, ping domain.Position
		late       time.Duration // how long the ping took to arrive
		want       domain.Discard
	}{
		"first":                        {ping: at(0, 0)},
		"no place":                     {ping: nowhere, want: domain.DiscardInvalid},
		"no time":                      {ping: never, want: domain.DiscardInvalid},
		"clock a little ahead":         {ping: at(0, 0), late: -5 * time.Second},
		"future":                       {ping: at(0, 0), late: -5*time.Second - 1, want: domain.DiscardFuture},
		"slow network":                 {ping: at(0, 0), late: 30 * time.Second},
		"stale":                        {ping: at(0, 0), late: 30*time.Second + 1, want: domain.DiscardStale},
		"repeated":                     {last: at(0, 0), ping: at(0, 0), want: domain.DiscardOutOfOrder},
		"older":                        {last: at(0, time.Second), ping: at(0, 0), want: domain.DiscardOutOfOrder},
		"at the limit":                 {last: at(0, 0), ping: at(265, 4*time.Second)}, // 167 m, and the error of the GPS
		"above the limit":              {last: at(0, 0), ping: at(268, 4*time.Second), want: domain.DiscardTooFast},
		"standing still, in a bad GPS": {last: at(0, 0), ping: at(90, time.Millisecond)},
		"jump after a while":           {last: at(0, 0), ping: at(100_000, 20*time.Second)},
	} {
		if got := filter.Check(test.last, test.ping, test.ping.RecordedAt.Add(test.late)); got != test.want {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}

func TestSpeedLimitIsConfigurable(t *testing.T) {
	last, ping := at(0, 0), at(2_000, 4*time.Second)
	if got := (domain.PingFilter{MaxSpeed: 3_000}).Check(last, ping, ping.RecordedAt); got != "" {
		t.Errorf("got %q", got)
	}
}
