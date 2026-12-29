package app

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/positions"
	"github.com/samuka7abr/larica/internal/delivery/postgres"
	"github.com/samuka7abr/larica/internal/platform/backoff"
)

const (
	// databaseTimeout is less than maxSnapshotAge, so that one slow answer does
	// not stop the positions.
	databaseTimeout = 2 * time.Second
	// maxSnapshotAge is how long the service trusts what it knows about the
	// active deliveries without reading them again.
	maxSnapshotAge = 3 * time.Second
)

// Tracker receives the pings of the drivers connected to this instance. It reads
// all the active deliveries at once from time to time, and so a ping does not
// need Postgres.
type Tracker struct {
	service *Service
	index   *positions.Index
	filter  delivery.PingFilter
	active  atomic.Pointer[snapshot]

	// The pings only leave here what happened. Run logs it, once.
	redisAnswered atomic.Bool
	redisFailure  atomic.Pointer[error]
}

// snapshot is what Postgres knew at some point.
type snapshot struct {
	readAt   time.Time
	byDriver map[string]delivery.Delivery
}

// NewTracker uses the clock of the service. The speed is in km/h.
func NewTracker(service *Service, index *positions.Index, maxSpeed float64) *Tracker {
	t := &Tracker{service: service, index: index, filter: delivery.PingFilter{MaxSpeed: maxSpeed}}
	t.active.Store(&snapshot{})
	return t
}

// Run refreshes after each interval, until ctx is done. No ping has an effect on
// an order before the first time.
func (t *Tracker) Run(ctx context.Context, interval time.Duration) error {
	database := outage{lost: "active deliveries cannot be read, positions will not reach the customers", back: "active deliveries can be read again"}
	redis := outage{lost: "positions are lost without Redis", back: "positions are being stored again"}
	for {
		database.report(ctx, t.Refresh(ctx))
		answered := t.redisAnswered.Swap(false)
		if failure := t.redisFailure.Swap(nil); failure != nil {
			redis.report(ctx, *failure)
		} else if answered {
			redis.report(ctx, nil)
		}
		if err := backoff.Wait(ctx, interval); err != nil {
			return err
		}
	}
}

// Refresh reads the active deliveries. It is not safe for concurrent use.
func (t *Tracker) Refresh(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, databaseTimeout)
	defer cancel()
	next := &snapshot{readAt: t.service.now(), byDriver: map[string]delivery.Delivery{}}
	active, err := postgres.Active(limited, t.service.pool)
	if err != nil {
		return err
	}
	for _, d := range active {
		next.byDriver[d.DriverID] = d
	}
	t.active.Store(next)
	return nil
}

// current returns the delivery of a driver, or the zero value if they have none.
// It returns false if that is not known, because Postgres stopped answering.
func (t *Tracker) current(driverID string) (delivery.Delivery, bool) {
	last := t.active.Load()
	return last.byDriver[driverID], t.service.now().Sub(last.readAt) <= maxSnapshotAge
}

// Connection is one stream of a driver, who may have others, even in other
// instances. It is not safe for concurrent use.
type Connection struct {
	tracker  *Tracker
	driverID string
	// last is the last good position that this connection knows about.
	last delivery.Position
}

// Connect starts to receive the pings of a driver.
func (t *Tracker) Connect(driverID string) *Connection {
	return &Connection{tracker: t, driverID: driverID}
}

// Ping handles one position. Whatever happens to it, the next ones can be good,
// so it only counts the result.
func (c *Connection) Ping(ctx context.Context, position delivery.Position) {
	pings.WithLabelValues(c.receive(ctx, position)).Inc()
}

// receive stores a good position. The one it is compared with is the last of any
// connection of the driver.
func (c *Connection) receive(ctx context.Context, position delivery.Position) string {
	if !positions.Supports(position.Location) {
		return string(delivery.DiscardInvalid)
	}
	position.RecordedAt = position.RecordedAt.Truncate(time.Millisecond) // as in Redis
	limited, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()
	d, known := c.tracker.current(c.driverID)
	update := positions.Update{DriverID: c.driverID, Position: position, Available: known && !d.Active()}
	if known && d.Status == delivery.StatusPickedUp {
		update.OrderID = d.OrderID
	}
	for {
		if discard := c.tracker.filter.Check(c.last, position, c.tracker.service.now()); discard != "" {
			return string(discard)
		}
		update.Last = c.last
		stored, err := c.tracker.index.Store(limited, update)
		if err != nil {
			c.last = position
			if ctx.Err() == nil {
				c.tracker.redisFailure.Store(&err)
			}
			return resultNotStored
		}
		c.tracker.redisAnswered.Store(true)
		// It is another one if a second connection was faster.
		c.last = stored
		if stored.Same(position) {
			return resultAccepted
		}
	}
}
