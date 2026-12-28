package consumer

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/twmb/franz-go/pkg/kadm"

	"github.com/samuka7abr/larica/internal/platform/backoff"
)

const lagInterval = 5 * time.Second

var (
	lagGauge = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "larica_consumer_lag",
		Help: "Messages of the topic that the group has not finished. Every instance reports the whole group.",
	}, []string{"group", "topic"})
	deadLetterCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_dead_letters_total",
		Help: "Invalid messages set aside by the group.",
	}, []string{"group", "topic"})
)

// watchLag asks Kafka instead of counting what is consumed, because the lag
// matters the most when a partition is stuck.
func (c *Consumer) watchLag(ctx context.Context) {
	admin := kadm.NewClient(c.client)
	for {
		if err := c.measureLag(ctx, admin); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "consumer lag unknown", "error", err)
		}
		if backoff.Wait(ctx, lagInterval) != nil {
			return
		}
	}
}

func (c *Consumer) measureLag(ctx context.Context, admin *kadm.Client) error {
	ctx, cancel := context.WithTimeout(ctx, lagInterval)
	defer cancel()
	groups, err := admin.Lag(ctx, c.group)
	if err != nil {
		return err
	}
	group := groups[c.group]
	if err := group.Error(); err != nil {
		return err
	}
	for _, lag := range group.Lag.TotalByTopic() {
		if _, ok := c.routes[lag.Topic]; ok {
			lagGauge.WithLabelValues(c.group, lag.Topic).Set(float64(lag.Lag))
		}
	}
	return nil
}
