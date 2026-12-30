package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/samuka7abr/larica/internal/order/domain"
	"github.com/samuka7abr/larica/internal/platform/backoff"
)

var (
	statusCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_order_transitions_total",
		Help: "Orders that entered each status. Those that entered refunding were compensated.",
	}, []string{"status"})
	sagaDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "larica_saga_duration_seconds",
		Help:    "Time from the creation of an order to its final status.",
		Buckets: []float64{.1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1800},
	}, []string{"status"})
	oldestGauge = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "larica_order_oldest_seconds",
		Help: "Time the order stuck the longest has spent in each status. Every instance reports all orders.",
	}, []string{"status"})
)

// A counter that starts at zero shows its first increase.
func init() {
	for _, status := range domain.Statuses() {
		statusCounter.WithLabelValues(string(status))
		if status.Final() {
			sagaDuration.WithLabelValues(string(status))
		}
	}
}

const ageInterval = 5 * time.Second

// RunAgeMetric measures how long the orders are stuck, until ctx is done. It
// asks the database at its own pace, whatever the rate of the scrapes.
func (s *Saga) RunAgeMetric(ctx context.Context) error {
	for {
		if err := s.MeasureAges(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "age of the orders unknown", "error", err)
		}
		if err := backoff.Wait(ctx, ageInterval); err != nil {
			return err
		}
	}
}

// MeasureAges sets the age of the oldest order in each status that is not final,
// zero where there is none.
func (s *Saga) MeasureAges(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, ageInterval)
	defer cancel()
	since, err := s.store.OldestOpen(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	for _, status := range domain.Statuses() {
		if status.Final() {
			continue
		}
		var age time.Duration
		if entered, ok := since[status]; ok {
			age = max(now.Sub(entered), 0)
		}
		oldestGauge.WithLabelValues(string(status)).Set(age.Seconds())
	}
	return nil
}

// observe counts an order that has just changed its status.
func observe(o *domain.Order) {
	statusCounter.WithLabelValues(string(o.Status)).Inc()
	if o.Status.Final() {
		sagaDuration.WithLabelValues(string(o.Status)).Observe(o.UpdatedAt.Sub(o.CreatedAt).Seconds())
	}
}
