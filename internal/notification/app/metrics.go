package app

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/samuka7abr/larica/internal/notification"
)

const (
	resultSent    = "sent"
	resultSkipped = "skipped"
	resultFailed  = "failed"
)

var notices = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "larica_notifications_total",
	Help: "Notices to the customers, by kind and by whether they were sent, skipped or failed and will be tried again.",
}, []string{"kind", "result"})

// A counter that starts at zero shows its first increase.
func init() {
	for _, kind := range []notification.Kind{
		notification.PaymentApproved, notification.Accepted, notification.DriverOnTheWay, notification.OutForDelivery,
		notification.Arriving, notification.Completed, notification.RefundStarted, notification.Ended,
	} {
		for _, result := range []string{resultSent, resultSkipped, resultFailed} {
			notices.WithLabelValues(string(kind), result)
		}
	}
}

func count(kind notification.Kind, result string) {
	notices.WithLabelValues(string(kind), result).Inc()
}
