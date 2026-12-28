// Package kafka creates clients with the settings shared by every service.
package kafka

import (
	"fmt"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// deliveryTimeout is how long a record may wait for its ack before failing.
const deliveryTimeout = 10 * time.Second

// NewClient connects to a comma-separated list of brokers. It does not fail
// when they are down: the client keeps trying in the background.
//
// The defaults of franz-go matter here: the producer is idempotent, waits for
// every in-sync replica, and when a record fails, the ones after it in the
// same partition fail too. That keeps the order of the events.
func NewClient(brokers string, options ...kgo.Opt) (*kgo.Client, error) {
	client, err := kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(strings.Split(brokers, ",")...),
		kgo.RecordDeliveryTimeout(deliveryTimeout),
	}, options...)...)
	if err != nil {
		return nil, fmt.Errorf("create kafka client: %w", err)
	}
	return client, nil
}
