package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/delivery/positions"
	"github.com/samuka7abr/larica/internal/delivery/postgres"
	"github.com/samuka7abr/larica/internal/platform/backoff"
)

const (
	// attemptInterval is how long a delivery waits between two searches.
	attemptInterval = 5 * time.Second
	// indexTimeout is generous for Redis, and short enough for a round to go on
	// without it.
	indexTimeout = time.Second
)

// Assigner finds drivers for the deliveries. Every instance of the service runs
// one, and they share the work through Postgres.
type Assigner struct {
	service *Service
	index   *positions.Index
	// indexDown avoids repeating the same warning in every round.
	indexDown bool
}

// NewAssigner uses the clock of the service.
func NewAssigner(service *Service, index *positions.Index) *Assigner {
	return &Assigner{service: service, index: index}
}

// Run starts a round after each interval, until ctx is done. All the state is in
// the database, so a restart only delays it.
func (a *Assigner) Run(ctx context.Context, interval time.Duration) error {
	for {
		if err := a.Round(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "assignment failed, trying again", "error", err)
		}
		if err := backoff.Wait(ctx, interval); err != nil {
			return err
		}
	}
}

// Round takes back the deliveries that were not picked up in time, and then
// searches once for each delivery that is due. It is not safe for concurrent
// use, except by different Assigners.
func (a *Assigner) Round(ctx context.Context) error {
	if err := a.takeBackLate(ctx); err != nil {
		return err
	}
	// What becomes due from here on is left for the next round.
	started := a.service.timestamp()
	answering := true
	for {
		d, err := postgres.ReserveSearch(ctx, a.service.pool, started, a.service.timestamp().Add(attemptInterval))
		if errors.Is(err, delivery.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// Without Redis, each search may take the whole timeout. Only those that
		// are about to give up still insist in this round.
		if !answering && !expired(d, started) {
			continue
		}
		var drivers []string
		drivers, answering = a.nearest(ctx, d)
		if err := a.offer(ctx, d, drivers); err != nil {
			return err
		}
	}
}

// offer gives the delivery to the first driver who is really free. If there is
// none, it gives up when the time is over.
func (a *Assigner) offer(ctx context.Context, d delivery.Delivery, drivers []string) error {
	for i, driver := range drivers {
		err := a.service.Assign(ctx, d.ID, driver)
		if errors.Is(err, delivery.ErrDriverUnavailable) {
			continue
		}
		if errors.Is(err, delivery.ErrWrongStatus) {
			return nil // cancelled, or assigned by another instance
		}
		if err != nil {
			return err
		}
		observeAssigned(d, a.service.timestamp())
		a.remove(ctx, drivers[:i+1])
		return nil
	}
	a.remove(ctx, drivers)

	err := a.service.change(ctx, d.ID, (*delivery.Delivery).GiveUp)
	if errors.Is(err, delivery.ErrNotExpired) || errors.Is(err, delivery.ErrWrongStatus) {
		return nil
	}
	if err == nil {
		outcomes.WithLabelValues(outcomeNoDriver).Inc()
	}
	return err
}

func (a *Assigner) takeBackLate(ctx context.Context) error {
	for {
		var late delivery.Delivery
		err := pgx.BeginFunc(ctx, a.service.pool, func(tx pgx.Tx) (err error) {
			late, err = postgres.LockLatePickup(ctx, tx, a.service.timestamp())
			if err != nil {
				return err
			}
			return a.service.apply(ctx, tx, late, (*delivery.Delivery).TakeBack)
		})
		if errors.Is(err, delivery.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		outcomes.WithLabelValues(outcomeLatePickup).Inc()
		slog.InfoContext(ctx, "driver did not pick up in time",
			"order_id", late.OrderID, "delivery_id", late.ID, "driver_id", late.DriverID)
	}
}

// nearest returns the candidates in the order they should be tried. It returns
// false if Redis did not answer.
func (a *Assigner) nearest(ctx context.Context, d delivery.Delivery) ([]string, bool) {
	limited, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()
	drivers, err := a.index.Nearest(limited, d.Pickup, a.service.timestamp())
	a.report(ctx, err)
	return d.Rank(drivers), err == nil
}

// remove hides busy drivers from the next searches. If it fails, they are only
// tried in vain.
func (a *Assigner) remove(ctx context.Context, drivers []string) {
	if len(drivers) == 0 {
		return
	}
	limited, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()
	a.report(ctx, a.index.Remove(limited, drivers...))
}

// report logs only when Redis stops or starts answering.
func (a *Assigner) report(ctx context.Context, err error) {
	if ctx.Err() != nil || a.indexDown == (err != nil) {
		return
	}
	a.indexDown = err != nil
	if a.indexDown {
		slog.WarnContext(ctx, "no driver can be found without Redis", "error", err)
	} else {
		slog.InfoContext(ctx, "Redis is answering again")
	}
}

func expired(d delivery.Delivery, now time.Time) bool {
	return !d.Deadline.IsZero() && !now.Before(d.Deadline)
}
