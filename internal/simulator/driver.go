package simulator

import (
	"time"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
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

// assign follows what Delivery says, on connection and after each change.
func (d *driver) assign(a *deliveryv1.Assignment, now time.Time) {
	id := a.GetDeliveryId()
	if id != "" && id == d.settled {
		return
	}
	d.settled = ""
	switch {
	case id == "":
		if d.delivery != nil { // cancelled, or given to another driver
			d.delivery = nil
			d.stop(now)
		}
	case d.delivery == nil || d.delivery.id != id:
		d.delivery = &delivery{
			id: id, orderID: a.GetOrderId(), pickedUp: a.GetPickedUp(),
			pickup: point(a.GetPickup()), dropoff: point(a.GetDropoff()),
		}
		to := d.delivery.pickup
		if d.delivery.pickedUp {
			to = d.delivery.dropoff
		}
		d.head(to, now)
	case a.GetPickedUp() && !d.delivery.pickedUp:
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

func point(p *commonv1.GeoPoint) routes.Point {
	return routes.Point{Latitude: p.GetLatitude(), Longitude: p.GetLongitude()}
}
