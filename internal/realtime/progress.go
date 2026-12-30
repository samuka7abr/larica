package realtime

import "time"

// Position is where the driver of an order was.
type Position struct {
	Point
	RecordedAt time.Time
	Live       bool // published just now, not read from the last one stored
}

// rank orders the statuses: a transition never goes back in it.
var rank = map[Status]int{
	"pending_payment": 1, "awaiting_restaurant": 2, "preparing": 3, "driver_assigned": 4,
	StatusPickedUp: 5, StatusDelivered: 6, "refunding": 7, StatusCancelled: 8,
}

// Known reports whether the status is one that an order can be in.
func (s Status) Known() bool { return rank[s] != 0 }

// Progress is what one client was told about an order. It decides what is news
// to that client. It starts with what the client already had.
type Progress struct {
	Told     State
	position time.Time // of the newest one told
}

// Advance takes a state of the order and returns what the client had and what it
// has now. They are equal if this instance is behind what the client was told.
func (p *Progress) Advance(state State) (from, to State) {
	from = p.Told
	if state.Status.Known() && rank[state.Status] < rank[from.Status] {
		return from, from
	}
	if state.Status == from.Status {
		state.Nearby = state.Nearby || from.Nearby // warn only once
	}
	p.Told = state
	return from, state
}

// Tracking reports whether the client follows the driver, which is only between
// the pickup and the delivery.
func (p *Progress) Tracking() bool { return p.Told.Status == StatusPickedUp }

// News reports whether the client is to be told the position, and counts it as
// told.
func (p *Progress) News(position Position) bool {
	if !p.Tracking() || !position.RecordedAt.After(p.position) {
		return false
	}
	p.position = position.RecordedAt
	return true
}
