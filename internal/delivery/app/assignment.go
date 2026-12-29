package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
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
	// searchers is how many deliveries a round searches for at once. One at a
	// time, each waits for two commits of the ones before it.
	searchers = 8
)

// Assigner finds drivers for the deliveries. Every instance of the service runs
// one, and they share the work through Postgres.
type Assigner struct {
	service *Service
	index   *positions.Index
	redis   outage
}

// NewAssigner uses the clock of the service.
func NewAssigner(service *Service, index *positions.Index) *Assigner {
	return &Assigner{service: service, index: index, redis: outage{
		lost: "no driver can be found without Redis", back: "Redis is answering again",
	}}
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
// searches once for each delivery that is due, several at a time. It is not
// safe for concurrent use, except by different Assigners.
func (a *Assigner) Round(ctx context.Context) error {
	if err := a.takeBackLate(ctx); err != nil {
		return err
	}
	// What becomes due from here on is left for the next round.
	round := &round{started: a.service.timestamp()}
	var searching sync.WaitGroup
	failures := make([]error, searchers)
	for i := range searchers {
		searching.Go(func() { failures[i] = a.search(ctx, round) })
	}
	searching.Wait()
	return errors.Join(failures...)
}

// round is what the searches of a round share.
type round struct {
	started time.Time
	// silent is set when Redis stops answering.
	silent atomic.Bool
	// trying has the drivers that a search is offering a delivery to. The others
	// pass them over, instead of waiting in Postgres for the same row.
	trying sync.Map
}

// search takes one due delivery after another until there is none.
func (a *Assigner) search(ctx context.Context, round *round) error {
	for {
		d, err := postgres.ReserveSearch(ctx, a.service.pool, round.started, a.service.timestamp().Add(attemptInterval))
		if errors.Is(err, delivery.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// Without Redis, each search may take the whole timeout. Only those that
		// are about to give up still insist in this round.
		if round.silent.Load() && !expired(d, round.started) {
			continue
		}
		drivers, answered := a.nearest(ctx, d)
		round.silent.Store(!answered)
		if err := a.offer(ctx, round, d, drivers); err != nil {
			return err
		}
	}
}

// offer gives the delivery to the first driver who is really free. If there is
// none, it gives up when the time is over.
func (a *Assigner) offer(ctx context.Context, round *round, d delivery.Delivery, drivers []string) error {
	var refused []string
	passedOver := false
	for _, driver := range drivers {
		if _, taken := round.trying.LoadOrStore(driver, true); taken {
			passedOver = true
			continue
		}
		err := a.service.Assign(ctx, d.ID, driver)
		round.trying.Delete(driver)
		if errors.Is(err, delivery.ErrDriverUnavailable) {
			refused = append(refused, driver)
			continue
		}
		if errors.Is(err, delivery.ErrWrongStatus) {
			return nil // cancelled, or assigned by another instance
		}
		if err != nil {
			return err
		}
		observeAssigned(d, a.service.timestamp())
		a.remove(ctx, append(refused, driver))
		return nil
	}
	a.remove(ctx, refused)
	// A driver who was passed over may still be free in the next round.
	if passedOver {
		return nil
	}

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
	a.redis.report(ctx, err)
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
	a.redis.report(ctx, a.index.Remove(limited, drivers...))
}

func expired(d delivery.Delivery, now time.Time) bool {
	return !d.Deadline.IsZero() && !now.Before(d.Deadline)
}
