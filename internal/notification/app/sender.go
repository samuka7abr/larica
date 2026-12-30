package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/samuka7abr/larica/internal/notification/domain"
	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Lease is for how long an instance keeps an order to itself. It is longer than
// sendTimeout, so two instances never send the notices of one order at once.
const Lease = 30 * time.Second

const (
	sendTimeout = 20 * time.Second
	minRetry    = time.Second
	maxRetry    = time.Minute
)

// Sender delivers the recorded notices, one order at a time and each order in
// the sequence of its life.
type Sender struct {
	queue    Queue
	provider Provider
	now      func() time.Time
	wake     backoff.Signal
}

// NewSender receives the provider and the clock.
func NewSender(queue Queue, provider Provider, now func() time.Time) *Sender {
	return &Sender{queue: queue, provider: provider, now: now, wake: backoff.NewSignal()}
}

// SendNext sends the pending notices of one order that is due. It returns false
// when there is none. A failure of the provider puts the order off and is not
// returned: only the database can fail it.
func (s *Sender) SendNext(ctx context.Context) (bool, error) {
	// Postgres keeps microseconds, and the lease is compared when it is given back.
	now := s.now().Truncate(time.Microsecond)
	order, found, err := s.queue.ClaimOrder(ctx, now, now.Add(Lease))
	if err != nil || !found {
		return false, err
	}
	batch, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return true, s.send(batch, order)
}

func (s *Sender) send(ctx context.Context, order Order) error {
	var sent, recorded int
	for _, n := range order.Notices {
		recorded = max(recorded, n.Step)
		if n.State == Sent {
			sent = max(sent, n.Step)
		}
	}
	for _, n := range order.Notices {
		if n.State != Pending {
			continue
		}
		log := slog.With("order_id", order.ID, "kind", n.Kind)
		if domain.Overtaken(n.Notice, sent, recorded) {
			if err := s.queue.Mark(ctx, order.ID, n.Kind, Skipped, s.now()); err != nil {
				return err
			}
			count(n.Kind, resultSkipped)
			log.InfoContext(ctx, "notice out of date, not sent")
			continue
		}
		if err := s.deliver(ctx, order, n); err != nil {
			count(n.Kind, resultFailed)
			delay := retryDelay(order.Attempts)
			log.WarnContext(ctx, "notice not sent, trying again later", "error", err, "delay", delay)
			// The time of the batch may be the one that ran out.
			return s.queue.Release(context.WithoutCancel(ctx), order, s.now().Add(delay), order.Attempts+1)
		}
		if err := s.queue.Mark(ctx, order.ID, n.Kind, Sent, s.now()); err != nil {
			return err
		}
		sent = max(sent, n.Step)
		count(n.Kind, resultSent)
		log.InfoContext(ctx, "notice sent")
	}
	// Due again at once: a notice may have been recorded while this one was busy.
	return s.queue.Release(ctx, order, s.now(), 0)
}

// deliver sends one notice within the trace of the event that caused it.
func (s *Sender) deliver(ctx context.Context, order Order, n Notice) (err error) {
	ctx = telemetry.Continue(ctx, n.Trace.Parent, n.Trace.State)
	ctx, span := telemetry.Start(ctx, "notification send "+string(n.Kind))
	defer func() { telemetry.End(span, err) }()
	return s.provider.Send(ctx, domain.Message{
		OrderID: order.ID, CustomerID: order.CustomerID, Kind: n.Kind, Text: n.Text,
	})
}

func retryDelay(attempts int) time.Duration {
	return min(minRetry<<min(attempts, 6), maxRetry)
}
