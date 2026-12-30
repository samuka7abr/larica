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
	// maxSearches is how many times in a row a delivery looks farther, when
	// the drivers it found turn out to be busy.
	maxSearches = 5
)

// Assigner finds drivers for the deliveries. Every instance of the service runs
// one, and they share the work through Postgres.
type Assigner struct {
	service *Service
	index   *positions.Index
	redis   outage
	wake    backoff.Signal
}

// NewAssigner uses the clock of the service.
func NewAssigner(service *Service, index *positions.Index) *Assigner {
	return &Assigner{service: service, index: index, wake: backoff.NewSignal(), redis: outage{
		lost: "no driver can be found without Redis", back: "Redis is answering again",
	}}
}

// Wake starts the next round now, for a delivery that was just requested.
func (a *Assigner) Wake() { a.wake.Set() }

// Run starts a round after each interval or wake, until ctx is done. All the state is in
// the database, so a restart only delays it.
func (a *Assigner) Run(ctx context.Context, interval time.Duration) error {
	for {
		if err := a.Round(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "assignment failed, trying again", "error", err)
		}
		if err := a.wake.Wait(ctx, interval); err != nil {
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
	// Most rounds have nothing to do, and one query tells.
	first, err := a.reserve(ctx, round)
	if errors.Is(err, delivery.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var searching sync.WaitGroup
	failures := make([]error, searchers)
	searching.Go(func() { failures[0] = a.search(ctx, round, first, nil) })
	for i := 1; i < searchers; i++ {
		searching.Go(func() {
			d, err := a.reserve(ctx, round)
			failures[i] = a.search(ctx, round, d, err)
		})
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

// reserve takes a due delivery, so that no other search takes it for a while.
func (a *Assigner) reserve(ctx context.Context, round *round) (delivery.Delivery, error) {
	return postgres.ReserveSearch(ctx, a.service.pool, round.started, a.service.timestamp().Add(attemptInterval))
}

// search handles what reserve returned, and then one due delivery after another
// until there is none.
func (a *Assigner) search(ctx context.Context, round *round, d delivery.Delivery, err error) error {
	for ; err == nil; d, err = a.reserve(ctx, round) {
		// Without Redis, each search may take the whole timeout. Only those that
		// are about to give up still insist in this round.
		if round.silent.Load() && !expired(d, round.started) {
			continue
		}
		if err := a.find(ctx, round, d); err != nil {
			return err
		}
	}
	if errors.Is(err, delivery.ErrNotFound) {
		return nil
	}
	return err
}

// find offers the delivery to the drivers around the restaurant. If there is
// none for it, it gives up when the time is over.
func (a *Assigner) find(ctx context.Context, round *round, d delivery.Delivery) error {
	for range maxSearches {
		drivers, answered := a.nearest(ctx, d)
		round.silent.Store(!answered)
		result, err := a.offer(ctx, round, d, drivers)
		if err != nil || result == settled {
			return err
		}
		if result == passedOver { // they may still be free in the next round
			return nil
		}
		if result == nobody {
			break
		}
		// Those who were refused have left the search, so the next one reaches
		// farther. A driver who has just been given a delivery comes back with
		// their pings until the tracker reads it, and those are the ones nearby.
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

// offerResult is how an offer to a list of drivers ended.
type offerResult int

const (
	settled    offerResult = iota // the delivery needs no other driver
	refused                       // some were busy, and none took it
	passedOver                    // the others are being offered other deliveries
	nobody                        // there was nobody to offer it to
)

// offer gives the delivery to the first driver who is really free.
func (a *Assigner) offer(ctx context.Context, round *round, d delivery.Delivery, drivers []string) (offerResult, error) {
	var busy []string
	result := nobody
	for _, driver := range drivers {
		if _, taken := round.trying.LoadOrStore(driver, true); taken {
			result = passedOver
			continue
		}
		err := a.service.Assign(ctx, d.ID, driver)
		round.trying.Delete(driver)
		if errors.Is(err, delivery.ErrDriverUnavailable) {
			busy = append(busy, driver)
			continue
		}
		if errors.Is(err, delivery.ErrWrongStatus) {
			return settled, nil // cancelled, or assigned by another instance
		}
		if err != nil {
			return settled, err
		}
		observeAssigned(d, a.service.timestamp())
		a.remove(ctx, append(busy, driver))
		return settled, nil
	}
	a.remove(ctx, busy)
	if len(busy) > 0 {
		return refused, nil
	}
	return result, nil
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
