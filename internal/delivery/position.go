package delivery

import (
	"math"
	"time"
)

const (
	earthRadius = 6_371_000 // meters
	// NearbyRadius is how close to the customer, in meters, a driver has to be
	// to have arrived.
	NearbyRadius = 200
	// DefaultMaxSpeed, in km/h, is more than any driver should reach.
	DefaultMaxSpeed = 150

	// The clocks of the phones are not exact.
	maxPingAhead = 5 * time.Second
	// maxPingAge has to be shorter than the time that Redis remembers a
	// position, less maxPingAhead. Otherwise an old ping could arrive after
	// the one that would refuse it was forgotten.
	maxPingAge = 30 * time.Second
	// trustPeriod is how long a position can refuse the next ones for being too
	// far. It is how a driver recovers when the position that was accepted is
	// the wrong one.
	trustPeriod = 20 * time.Second
	// gpsError, in meters, is how much a driver who is standing still may seem
	// to move.
	gpsError = 100
)

// DistanceTo returns the meters between two points, over the surface.
func (l Location) DistanceTo(other Location) float64 {
	const degree = math.Pi / 180
	halfSine := func(degrees float64) float64 { return math.Pow(math.Sin(degrees*degree/2), 2) }
	h := halfSine(other.Latitude-l.Latitude) +
		math.Cos(l.Latitude*degree)*math.Cos(other.Latitude*degree)*halfSine(other.Longitude-l.Longitude)
	return 2 * earthRadius * math.Asin(math.Sqrt(min(h, 1)))
}

// Position is where a driver was, by their own clock.
type Position struct {
	Location   Location
	RecordedAt time.Time
}

// Same compares the moment, and not how it is written.
func (p Position) Same(other Position) bool {
	return p.Location == other.Location && p.RecordedAt.Equal(other.RecordedAt)
}

// Discard is why a ping was refused. It is empty for a good one.
type Discard string

// Reasons to refuse a ping.
const (
	DiscardInvalid    Discard = "invalid"
	DiscardFuture     Discard = "future"
	DiscardStale      Discard = "stale"
	DiscardOutOfOrder Discard = "out_of_order"
	DiscardTooFast    Discard = "too_fast"
)

// PingFilter refuses the pings that cannot be true.
type PingFilter struct {
	MaxSpeed float64 // km/h
}

// Check compares a ping with the last one that was accepted, or with the zero
// value if there is none. A refused ping must not be used in the next check.
func (f PingFilter) Check(last, ping Position, now time.Time) Discard {
	switch {
	case ping.RecordedAt.IsZero() || !ping.Location.Valid():
		return DiscardInvalid
	case ping.RecordedAt.After(now.Add(maxPingAhead)):
		return DiscardFuture
	case ping.RecordedAt.Before(now.Add(-maxPingAge)):
		return DiscardStale
	case last.RecordedAt.IsZero():
		return ""
	}
	elapsed := ping.RecordedAt.Sub(last.RecordedAt)
	if elapsed <= 0 {
		return DiscardOutOfOrder
	}
	reachable := gpsError + f.MaxSpeed*1000*elapsed.Hours()
	if elapsed < trustPeriod && last.Location.DistanceTo(ping.Location) > reachable {
		return DiscardTooFast
	}
	return ""
}
