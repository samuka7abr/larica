package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/outbox/sqlcgen"
)

// relayLock is the advisory lock held by the active relay. Advisory locks
// belong to a database, so services never compete with each other.
const relayLock = 7_266_001

const (
	batchSize = 500
	// pollInterval is how long an event may sit in the outbox of an idle
	// relay that was not woken, and an order goes through several outboxes. An
	// empty poll reads an empty index.
	pollInterval  = 10 * time.Millisecond
	retryInterval = time.Second
)

// Relay publishes the outbox to Kafka, in the order it was written. Every
// instance of a service runs one, but only the holder of the lock publishes.
type Relay struct {
	pool   *pgxpool.Pool
	client *kgo.Client
	wake   backoff.Signal
}

// NewRelay does not take ownership of the pool nor of the client.
func NewRelay(pool *pgxpool.Pool, client *kgo.Client) *Relay {
	return &Relay{pool: pool, client: client, wake: backoff.NewSignal()}
}

// WakeOn makes setting signal wake the relay too. Call it before Run.
func (r *Relay) WakeOn(signal backoff.Signal) { r.wake = signal }

// Wake makes an idle relay look at the outbox now. It never blocks.
func (r *Relay) Wake() { r.wake.Set() }

// Run publishes until ctx is done. It survives failures of Postgres and Kafka.
func (r *Relay) Run(ctx context.Context) error {
	for {
		err := r.lead(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.WarnContext(ctx, "outbox relay interrupted, trying again", "error", err)
		if err := backoff.Wait(ctx, retryInterval); err != nil {
			return err
		}
	}
}

// lead waits for the lock and publishes until something fails.
func (r *Relay) lead(ctx context.Context) error {
	pooled, err := r.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	// The lock lives as long as the connection. Reading and marking use this
	// same connection, so losing the lock also stops the relay.
	conn := pooled.Hijack()
	defer func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), retryInterval)
		defer cancel()
		_ = conn.Close(closing)
	}()
	// All this connection writes are the marks, and a mark lost in a crash only
	// publishes an event again, which consumers discard. No batch waits for the
	// disk.
	if _, err := conn.Exec(ctx, "SET synchronous_commit TO off"); err != nil {
		return fmt.Errorf("relay without waiting for the disk: %w", err)
	}

	for {
		var leader bool
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", int64(relayLock)).Scan(&leader); err != nil {
			return fmt.Errorf("try relay lock: %w", err)
		}
		if leader {
			break
		}
		if err := backoff.Wait(ctx, retryInterval); err != nil {
			return err
		}
	}

	slog.InfoContext(ctx, "outbox relay is active")
	for {
		published, err := r.publishBatch(ctx, conn)
		if err != nil {
			return err
		}
		if published == batchSize {
			continue
		}
		if err := r.wake.Wait(ctx, pollInterval); err != nil {
			return err
		}
	}
}

func (r *Relay) publishBatch(ctx context.Context, conn *pgx.Conn) (int, error) {
	queries := sqlcgen.New(conn)
	pending, err := queries.PendingMessages(ctx, batchSize)
	if err != nil {
		return 0, fmt.Errorf("read the outbox: %w", err)
	}
	if len(pending) == 0 {
		return 0, nil
	}

	records := make([]*kgo.Record, len(pending))
	messages := make(map[*kgo.Record]sqlcgen.PendingMessagesRow, len(pending))
	for i, message := range pending {
		records[i] = &kgo.Record{Topic: message.Topic, Key: []byte(message.Key), Value: message.Payload}
		messages[records[i]] = message
	}
	var acknowledged []int64
	var failure error
	for _, result := range r.client.ProduceSync(ctx, records...) {
		if result.Err == nil {
			message := messages[result.Record]
			acknowledged = append(acknowledged, message.ID)
			slog.DebugContext(ctx, "event acknowledged", "event_id", message.EventID, "order_id", message.Key)
		} else if failure == nil {
			failure = fmt.Errorf("publish event of order_id %s: %w", result.Record.Key, result.Err)
		}
	}

	// A crash before this line publishes the same events again, with the same
	// event_id. Consumers discard them.
	if len(acknowledged) > 0 {
		if err := queries.MarkPublished(ctx, acknowledged); err != nil {
			return 0, errors.Join(failure, fmt.Errorf("mark events as published: %w", err))
		}
	}
	return len(acknowledged), failure
}
