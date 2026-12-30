// Package app has the use cases of the Payment service.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/payment/adapters/events"
	"github.com/samuka7abr/larica/internal/payment/adapters/pg"
	"github.com/samuka7abr/larica/internal/payment/domain"
	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/platform/consumer"
	"github.com/samuka7abr/larica/internal/platform/outbox"
)

const (
	providerTimeout = 5 * time.Second
	chargeAttempts  = 3
	retryDelay      = 200 * time.Millisecond
)

// Service charges and refunds orders. It runs inside the transaction of the
// consumer: if anything fails after the provider answered, everything is
// rolled back and the next attempt repeats the call with the same key.
type Service struct {
	provider domain.Provider
	newID    func() uuid.UUID
	now      func() time.Time
}

// NewService receives the clock and the generator of payment and event IDs.
func NewService(provider domain.Provider, newID func() uuid.UUID, now func() time.Time) *Service {
	return &Service{provider: provider, newID: newID, now: now}
}

// Charge charges an order at most once, whatever the number of requests.
func (s *Service) Charge(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, customerID string, amountCents int64) error {
	p := domain.Payment{
		ID:          s.newID(),
		OrderID:     orderID,
		CustomerID:  customerID,
		AmountCents: amountCents,
		Status:      domain.StatusPending,
	}
	inserted, err := pg.Insert(ctx, tx, p, s.now())
	if err != nil {
		return err
	}
	if !inserted {
		slog.InfoContext(ctx, "order already charged, request ignored", "order_id", orderID)
		return nil
	}

	charge, err := s.charge(ctx, orderID, amountCents)
	if err != nil {
		return err
	}
	p.ProviderReference, p.DeclineReason = charge.Reference, charge.DeclineReason
	var event domain.Event
	if charge.Approved {
		p.Status = domain.StatusApproved
		event = domain.Approved{PaymentID: p.ID, AmountCents: amountCents}
	} else {
		p.Status = domain.StatusDeclined
		event = domain.Declined{PaymentID: p.ID, Reason: charge.DeclineReason}
	}
	return s.save(ctx, tx, p, event)
}

// charge declines the payment when the provider insists in not answering, but
// only if it is certain that nothing was charged. After an ambiguous error the
// consumer has to ask again until the provider tells what happened.
func (s *Service) charge(ctx context.Context, orderID uuid.UUID, amountCents int64) (domain.Charge, error) {
	for attempt := 1; ; attempt++ {
		charge, err := s.askCharge(ctx, orderID, amountCents)
		if !errors.Is(err, domain.ErrUnavailable) {
			return charge, err
		}
		slog.WarnContext(ctx, "payment provider unavailable", "order_id", orderID, "attempt", attempt)
		if attempt == chargeAttempts {
			return domain.Charge{DeclineReason: domain.DeclineProviderError}, nil
		}
		if err := backoff.Wait(ctx, retryDelay); err != nil {
			return domain.Charge{}, err
		}
	}
}

func (s *Service) askCharge(ctx context.Context, orderID uuid.UUID, amountCents int64) (domain.Charge, error) {
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	return s.provider.Charge(ctx, domain.ChargeKey(orderID), amountCents)
}

// Refund returns the money of an approved payment at most once. It never gives
// up: any failure makes the consumer try again.
func (s *Service) Refund(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, amountCents int64) error {
	p, err := pg.Lock(ctx, tx, orderID)
	if errors.Is(err, pg.ErrNotFound) {
		// Order asks for the charge first, and in the same partition.
		return fmt.Errorf("%w: refund of an order that was never charged", consumer.ErrInvalid)
	}
	if err != nil {
		return err
	}
	switch {
	case p.Status == domain.StatusRefunded:
		slog.InfoContext(ctx, "order already refunded, request ignored", "order_id", orderID)
		return nil
	case p.Status != domain.StatusApproved:
		return fmt.Errorf("%w: refund of a %s payment", consumer.ErrInvalid, p.Status)
	case p.AmountCents != amountCents:
		return fmt.Errorf("%w: refund of %d cents for a payment of %d", consumer.ErrInvalid, amountCents, p.AmountCents)
	}

	asking, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	if err := s.provider.Refund(asking, domain.RefundKey(orderID), p.ProviderReference, amountCents); err != nil {
		return err
	}
	p.Status = domain.StatusRefunded
	return s.save(ctx, tx, p, domain.Refunded{PaymentID: p.ID, AmountCents: amountCents})
}

func (s *Service) save(ctx context.Context, tx pgx.Tx, p domain.Payment, event domain.Event) error {
	now := s.now()
	if err := pg.Update(ctx, tx, p, now); err != nil {
		return err
	}
	message, err := events.Encode(ctx, s.newID(), p.OrderID, now, event)
	if err != nil {
		return err
	}
	if err := outbox.Write(ctx, tx, message); err != nil {
		return err
	}
	slog.InfoContext(ctx, "payment "+string(p.Status), "order_id", p.OrderID, "event_id", message.EventID)
	return nil
}
