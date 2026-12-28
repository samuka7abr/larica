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
		Help: "Messages of the topic that the group has not finished. Every instance reports the whole group, or itself if the service has no group.",
	}, []string{"group", "topic"})
	deadLetterCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_dead_letters_total",
		Help: "Invalid messages set aside by the group.",
	}, []string{"group", "topic"})

	skippedCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "larica_skipped_messages_total",
		Help: "Invalid messages skipped by a service without a group. Each instance counts its own.",
	}, []string{"group", "topic"})
)

// watchLag asks Kafka instead of counting what is consumed, because the lag
// matters the most when a partition is stuck.
func watchLag(ctx context.Context, measure func(ctx context.Context) error) {
	attempt := func() error {
		ctx, cancel := context.WithTimeout(ctx, lagInterval)
		defer cancel()
		return measure(ctx)
	}
	for {
		if err := attempt(); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "consumer lag unknown", "error", err)
		}
		if backoff.Wait(ctx, lagInterval) != nil {
			return
		}
	}
}

func (c *Consumer) measureLag(ctx context.Context, admin *kadm.Client) error {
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
