package invariants

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	deliveriesv1 "github.com/samuka7abr/larica/gen/larica/events/deliveries/v1"
	"github.com/samuka7abr/larica/internal/platform/kafka"
)

const (
	deliveriesTopic = "deliveries"
	// Every dead letter topic ends like this (consumer.DeadLetterTopic).
	deadLetterSuffix = ".dlq"
)

// readTopics reports the dead letters and returns, for each order, the IDs of
// its arrival notices. The same event published twice has the same ID.
//
// It reads the partitions directly: no consumer group and no commit.
func (c *Checker) readTopics(ctx context.Context, report *Report, since time.Time) (map[string]map[string]bool, error) {
	client, err := kafka.NewClient(c.brokers)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	admin := kadm.NewClient(client)

	details, err := admin.ListTopics(ctx)
	if err != nil {
		return nil, fmt.Errorf("list topics: %w", err)
	}
	if !details.Has(deliveriesTopic) {
		return nil, fmt.Errorf("topic %s does not exist", deliveriesTopic)
	}
	topics := slices.DeleteFunc(details.Names(), func(name string) bool {
		return name != deliveriesTopic && !strings.HasSuffix(name, deadLetterSuffix)
	})

	nearby := map[string]map[string]bool{}
	err = readSince(ctx, client, admin, since, topics, func(record *kgo.Record) {
		orderID := string(record.Key)
		if record.Topic != deliveriesTopic {
			// Neither the message nor its error are printed: they may carry an address.
			report.add(orderID, "message in %s, partition %d, offset %d", record.Topic, record.Partition, record.Offset)
			return
		}
		var event deliveriesv1.DeliveryEvent
		// An invalid message is found in the dead letter topic of who read it.
		if proto.Unmarshal(record.Value, &event) != nil || event.GetDeliveryDriverNearby() == nil {
			return
		}
		if nearby[orderID] == nil {
			nearby[orderID] = map[string]bool{}
		}
		nearby[orderID][event.GetMetadata().GetEventId()] = true
	})
	return nearby, err
}

// readSince calls handle for each message of the topics sent from since up to
// the end that they have now.
func readSince(ctx context.Context, client *kgo.Client, admin *kadm.Client, since time.Time, topics []string, handle func(*kgo.Record)) error {
	ends, err := admin.ListEndOffsets(ctx, topics...)
	if err := errors.Join(err, ends.Error()); err != nil {
		return fmt.Errorf("list end offsets: %w", err)
	}
	starts, err := admin.ListOffsetsAfterMilli(ctx, since.UnixMilli(), topics...)
	if err := errors.Join(err, starts.Error()); err != nil {
		return fmt.Errorf("list start offsets: %w", err)
	}

	type partition struct {
		topic string
		id    int32
	}
	missing, from := map[partition]int64{}, map[string]map[int32]kgo.Offset{}
	ends.Each(func(end kadm.ListedOffset) {
		start, ok := starts.Lookup(end.Topic, end.Partition)
		if !ok || start.Offset >= end.Offset {
			return
		}
		missing[partition{end.Topic, end.Partition}] = end.Offset
		if from[end.Topic] == nil {
			from[end.Topic] = map[int32]kgo.Offset{}
		}
		from[end.Topic][end.Partition] = kgo.NewOffset().At(start.Offset)
	})
	client.AddConsumePartitions(from)

	for len(missing) > 0 {
		fetches := client.PollFetches(ctx)
		if err := fetches.Err(); err != nil {
			return fmt.Errorf("fetch: %w", err)
		}
		fetches.EachRecord(func(record *kgo.Record) {
			at := partition{record.Topic, record.Partition}
			end, ok := missing[at]
			if !ok || record.Offset >= end {
				return
			}
			if record.Offset+1 == end {
				delete(missing, at)
			}
			if !record.Timestamp.Before(since.Truncate(time.Millisecond)) {
				handle(record)
			}
		})
	}
	return nil
}
