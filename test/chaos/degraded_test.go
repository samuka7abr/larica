//go:build chaos

package chaos_test

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// pause lets the system run that long with whatever is broken.
func pause(t *testing.T, duration time.Duration) {
	t.Helper()
	select {
	case <-time.After(duration):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}

// countDeliveries counts the deliveries in a status that changed after
// since, waiting for at least one.
func countDeliveries(t *testing.T, status string, since time.Time) (n int) {
	t.Helper()
	deliveries := database(t, "delivery")
	testenv.Eventually(t, time.Minute, func() error {
		err := deliveries.QueryRow(t.Context(),
			"SELECT count(*) FROM deliveries WHERE status = $1 AND updated_at >= $2", status, since).Scan(&n)
		if err == nil && n == 0 {
			err = fmt.Errorf("no delivery became %s", status)
		}
		return err
	})
	return n
}

// Redis only indexes positions: losing all of it must not strand an order, and
// the database does not let a driver hold two deliveries.
func TestRedisDownAndErased(t *testing.T) {
	l := startLoad(t)
	// Some delivery has to be on the road when Redis goes away.
	countDeliveries(t, "picked_up", l.since)
	outage(t, l, "redis", 30*time.Second, func() {
		n := countDeliveries(t, "completed", time.Now())
		t.Logf("%d deliveries completed without Redis", n)
	})
	compose(t, nil, "exec", "-T", "redis", "redis-cli", "-e", "flushall")
	l.verify(t, false)
}

// docker runs a command of Docker that Compose does not have.
func docker(t *testing.T, arguments ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, "docker", arguments...).CombinedOutput()
	if err != nil {
		t.Errorf("docker %v: %v\n%s", arguments, err, output)
	}
	return strings.TrimSpace(string(output))
}

// Payment keeps running without the network, and goes on from where it was.
func TestPaymentCutFromTheNetwork(t *testing.T) {
	l := startLoad(t)
	l.waitAccepted(t, 5)
	container := strings.TrimSpace(compose(t, nil, "ps", "--quiet", "payment"))
	network := docker(t, "inspect", "--format", "{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{end}}", container)
	reconnect := sync.OnceFunc(func() { docker(t, "network", "connect", "--alias", "payment", network, container) })
	t.Cleanup(reconnect)
	docker(t, "network", "disconnect", network, container)

	id := l.waitAccepted(t, 1)
	pause(t, 30*time.Second)
	_, _, status, err := call(t.Context(), http.MethodGet, "/orders/"+id.String(), l.bearer, "")
	if err != nil || status == "delivered" || status == "cancelled" {
		t.Fatalf("order created with Payment cut off is %q, %v: the failure had no effect", status, err)
	}
	reconnect()
	l.verify(t, true)
}

// A provider that is slow and fails half of the time refuses or charges once.
func TestUnstableProvider(t *testing.T) {
	restore := restorer(t, "payment")
	started := time.Now()
	compose(t, []string{"PAYMENT_ERROR_RATE=0.5", "PAYMENT_LATENCY=200ms"},
		"up", "--detach", "--no-build", "--no-deps", "--wait", "payment")
	l := startLoad(t)
	l.waitAccepted(t, 60)
	testenv.Eventually(t, time.Minute, func() error {
		logs := compose(t, nil, "logs", "--since", started.UTC().Format(time.RFC3339), "payment")
		if !strings.Contains(logs, "payment provider unavailable") {
			return fmt.Errorf("the provider did not fail yet")
		}
		return nil
	})
	restore()
	l.verify(t, true)
}

// groups has the topics read by each service.
var groups = map[string][]string{
	"order":        {"payments", "restaurants", "deliveries"},
	"payment":      {"orders"},
	"restaurant":   {"orders"},
	"delivery":     {"orders"},
	"notification": {"orders", "deliveries"},
}

// waitIdle waits until every service has read everything.
func waitIdle(t *testing.T) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(broker))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	admin := kadm.NewClient(client)
	testenv.Eventually(t, recovery, func() error {
		for group, topics := range groups {
			ends, err := admin.ListEndOffsets(t.Context(), topics...)
			if err != nil {
				return err
			}
			committed, err := admin.FetchOffsets(t.Context(), group)
			if err != nil {
				return err
			}
			var lag error
			ends.Each(func(end kadm.ListedOffset) {
				offset, ok := committed.Lookup(end.Topic, end.Partition)
				if end.Offset > 0 && (!ok || offset.At < end.Offset) {
					lag = fmt.Errorf("%s has not read all of %s", group, end.Topic)
				}
			})
			if lag != nil {
				return lag
			}
		}
		return nil
	})
}

// duplicateEvents publishes a copy of every new event until the end of the
// test. It returns how many copies there are so far.
func duplicateEvents(t *testing.T) (count func() int64) {
	t.Helper()
	const mark = "chaos-copy"
	admin, err := kgo.NewClient(kgo.SeedBrokers(broker))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	ends, err := kadm.NewClient(admin).ListEndOffsets(t.Context(), "orders", "payments", "restaurants", "deliveries")
	if err != nil {
		t.Fatal(err)
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(broker), kgo.ConsumePartitions(ends.KOffsets()),
		kgo.RecordPartitioner(kgo.ManualPartitioner()))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	var copies atomic.Int64
	var running sync.WaitGroup
	running.Go(func() {
		for ctx.Err() == nil {
			client.PollFetches(ctx).EachRecord(func(record *kgo.Record) {
				if len(record.Headers) > 0 && record.Headers[0].Key == mark {
					return
				}
				duplicate := &kgo.Record{
					Topic: record.Topic, Partition: record.Partition, Key: record.Key, Value: record.Value,
					Headers: []kgo.RecordHeader{{Key: mark}},
				}
				if client.ProduceSync(ctx, duplicate).FirstErr() == nil {
					copies.Add(1)
				}
			})
		}
	})
	t.Cleanup(func() { cancel(); running.Wait(); client.Close() })
	return copies.Load
}

func TestEveryEventDeliveredTwice(t *testing.T) {
	// Rejections, so that there are refunds to repeat too.
	restore := restorer(t, "restaurant")
	compose(t, []string{"RESTAURANT_REJECT_RATE=0.5"}, "up", "--detach", "--no-build", "--no-deps", "--wait", "restaurant")
	duplicated := duplicateEvents(t)
	l := startLoad(t)
	l.waitAccepted(t, 60)
	l.stop()
	// Twice: until the orders end, and again after the last copies are read.
	l.check(t, true)
	waitIdle(t)
	l.check(t, true)
	restore()

	ids := make([]string, len(l.accepted))
	for i, id := range l.accepted {
		ids[i] = id.String()
	}
	if n := duplicated(); n < int64(2*len(ids)) {
		t.Fatalf("only %d events were duplicated: the failure had little effect", n)
	}
	// The provider hides repeated calls, so also check what Payment announced:
	// one result for each order and one for each refund.
	var cancelled, announced int
	err := database(t, "order").QueryRow(t.Context(),
		"SELECT count(*) FROM orders WHERE status = 'cancelled' AND id = ANY($1::uuid[])", ids).Scan(&cancelled)
	if err != nil {
		t.Fatal(err)
	}
	err = database(t, "payment").QueryRow(t.Context(), "SELECT count(*) FROM outbox WHERE key = ANY($1)", ids).Scan(&announced)
	if want := len(ids) + cancelled; err != nil || announced != want {
		t.Errorf("Payment announced %d results, want %d, %v", announced, want, err)
	}
	t.Logf("%d events duplicated, %d orders cancelled", duplicated(), cancelled)
}
