package app

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/samuka7abr/larica/internal/order"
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
)

// A counter that starts at zero shows its first increase.
func init() {
	for _, status := range order.Statuses() {
		statusCounter.WithLabelValues(string(status))
		if status.Final() {
			sagaDuration.WithLabelValues(string(status))
		}
	}
}

// observe counts an order that has just changed its status.
func observe(o *order.Order) {
	statusCounter.WithLabelValues(string(o.Status)).Inc()
	if o.Status.Final() {
		sagaDuration.WithLabelValues(string(o.Status)).Observe(o.UpdatedAt.Sub(o.CreatedAt).Seconds())
	}
}
