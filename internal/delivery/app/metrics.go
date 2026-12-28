package app

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/samuka7abr/larica/internal/delivery"
)

const (
	outcomeAssigned   = "assigned"
	outcomeNoDriver   = "no_driver"
	outcomeLatePickup = "late_pickup"
)

var (
	outcomes = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_assignments_total",
		Help: "Deliveries given to a driver, left without one, or taken back from a driver who did not pick up in time.",
	}, []string{"outcome"})
	assignmentDuration = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "larica_assignment_duration_seconds",
		Help:    "Time from the request of a delivery to its first driver.",
		Buckets: []float64{.1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 90, 120, 180},
	})
)

// A counter that starts at zero shows its first increase.
func init() {
	for _, outcome := range []string{outcomeAssigned, outcomeNoDriver, outcomeLatePickup} {
		outcomes.WithLabelValues(outcome)
	}
}

// observeAssigned receives the delivery as it was during the search.
func observeAssigned(d delivery.Delivery, now time.Time) {
	outcomes.WithLabelValues(outcomeAssigned).Inc()
	// Only the first search has a deadline. The time of the others would include
	// the wait for the pickup.
	if !d.Deadline.IsZero() {
		assignmentDuration.Observe(max(0, now.Sub(d.RequestedAt).Seconds()))
	}
}
