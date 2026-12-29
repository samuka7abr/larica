package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/service"
)

const (
	cleanupBatch    = 1000
	cleanupInterval = time.Minute
	cleanupTimeout  = 30 * time.Second

	defaultOutboxRetention    = 72 * time.Hour
	defaultProcessedRetention = 14 * 24 * time.Hour
	// The topics keep messages for 7 days, the default of Kafka. An event read
	// again after its record is gone would be applied again.
	minProcessedRetention = 8 * 24 * time.Hour
)

var deletedCounter = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "larica_cleanup_deleted_rows_total",
	Help: "Expired rows deleted from the table.",
}, []string{"table"})

// retention is for how long the rows that are no longer needed are kept.
type retention struct{ outbox, processed time.Duration }

func retentionFromEnv() (kept retention, err error) {
	kept.outbox, err = service.EnvOr("OUTBOX_RETENTION", defaultOutboxRetention, atLeast(time.Nanosecond))
	if err != nil {
		return kept, err
	}
	kept.processed, err = service.EnvOr("PROCESSED_EVENTS_RETENTION", defaultProcessedRetention, atLeast(minProcessedRetention))
	return kept, err
}

func atLeast(minimum time.Duration) func(string) (time.Duration, error) {
	return func(text string) (time.Duration, error) {
		d, err := time.ParseDuration(text)
		if err == nil && d < minimum {
			err = fmt.Errorf("%s is too short, the minimum is %s", d, minimum)
		}
		return d, err
	}
}

type expiry struct {
	table     string
	retention time.Duration
	delete    func(ctx context.Context, pool *pgxpool.Pool, before time.Time, limit int) (int64, error)
}

// clean deletes what has expired, now and then at every interval, until ctx is
// done. A failure is only logged: it must not stop the rest of the service.
func clean(ctx context.Context, pool *pgxpool.Pool, kept retention, now func() time.Time, interval time.Duration) error {
	each := func(e expiry) func(context.Context) error {
		return func(ctx context.Context) error {
			failing := false
			for {
				err := e.purge(ctx, pool, now)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// Once per outage, not once per try.
				if err != nil && !failing {
					slog.ErrorContext(ctx, "cleanup failed, trying again later", "table", e.table, "error", err)
				} else if err == nil && failing {
					slog.InfoContext(ctx, "cleanup works again", "table", e.table)
				}
				failing = err != nil
				if err := backoff.Wait(ctx, interval); err != nil {
					return err
				}
			}
		}
	}
	return service.RunAll(ctx,
		each(expiry{"outbox", kept.outbox, outbox.DeletePublished}),
		each(expiry{"processed_events", kept.processed, consumer.DeleteProcessed}))
}

// purge deletes batch after batch, each in its own transaction, until there is
// less than a whole one left.
func (e expiry) purge(ctx context.Context, pool *pgxpool.Pool, now func() time.Time) error {
	before := now().Add(-e.retention)
	for {
		attempt, cancel := context.WithTimeout(ctx, cleanupTimeout)
		deleted, err := e.delete(attempt, pool, before, cleanupBatch)
		cancel()
		if err != nil {
			return errors.Join(err, ctx.Err())
		}
		deletedCounter.WithLabelValues(e.table).Add(float64(deleted))
		if deleted < cleanupBatch {
			return nil
		}
	}
}
