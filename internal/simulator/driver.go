package simulator

import (
	"time"

	"github.com/samuka7abr/larica/internal/simulator/routes"
)

type delivery struct {
	id, orderID     string
	pickup, dropoff routes.Point
	pickedUp        bool
}

// driver is one simulated driver. Its position depends only on the clock, so
// it keeps moving while the connection is down.
type driver struct {
	id     string
	routes routes.File
	speed  float64 // meters per second

	// The current leg. An idle driver has a path with a single point.
	path  []routes.Point
	since time.Time

	delivery *delivery
	// settled is a delivery that is over for this driver, although Delivery may
	// still send it for a moment.
	settled string
	// heard tells that a ping was sent from the end of the leg.
	heard bool
}

func (d *driver) position(now time.Time) routes.Point {
	return routes.Along(d.path, d.speed*now.Sub(d.since).Seconds())
}

func (d *driver) arrived(now time.Time) bool {
	return d.speed*now.Sub(d.since).Seconds() >= routes.Length(d.path)
}

// assign follows what Delivery says, on connection and after each change. A nil
// assignment means that there is nothing to do.
func (d *driver) assign(next *delivery, now time.Time) {
	if next != nil && next.id == d.settled {
		return
	}
	d.settled = ""
	switch {
	case next == nil:
		if d.delivery != nil { // cancelled, or given to another driver
			d.delivery = nil
			d.stop(now)
		}
	case d.delivery == nil || d.delivery.id != next.id:
		d.delivery = next
		to := next.pickup
		if next.pickedUp {
			to = next.dropoff
		}
		d.head(to, now)
	case next.pickedUp && !d.delivery.pickedUp:
		d.pickedUp(now)
	}
}

func (d *driver) pickedUp(now time.Time) {
	d.delivery.pickedUp = true
	d.head(d.delivery.dropoff, now)
}

// settle ends the current delivery: it was completed, or refused.
func (d *driver) settle(now time.Time) {
	d.settled, d.delivery = d.delivery.id, nil
	d.stop(now)
}

func (d *driver) head(to routes.Point, now time.Time) {
	d.path, d.since, d.heard = d.routes.Path(d.position(now), to), now, false
}

func (d *driver) stop(now time.Time) {
	d.path, d.since, d.heard = []routes.Point{d.position(now)}, now, false
}
