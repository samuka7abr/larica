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

	// The other results of a ping are the reasons to discard it.
	resultAccepted  = "accepted"
	resultNotStored = "not_stored" // it was good, but Redis did not answer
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
	pings = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_pings_total",
		Help: "Positions sent by the drivers, by whether they were accepted or why not.",
	}, []string{"result"})
	connectedDrivers = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "larica_connected_drivers",
		Help: "Open streams of drivers. A driver with two of them counts twice.",
	})
)

// A counter that starts at zero shows its first increase.
func init() {
	for _, outcome := range []string{outcomeAssigned, outcomeNoDriver, outcomeLatePickup} {
		outcomes.WithLabelValues(outcome)
	}
	for _, result := range []string{
		resultAccepted, resultNotStored, string(delivery.DiscardInvalid), string(delivery.DiscardFuture),
		string(delivery.DiscardStale), string(delivery.DiscardOutOfOrder), string(delivery.DiscardTooFast),
	} {
		pings.WithLabelValues(result)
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
