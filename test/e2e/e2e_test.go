//go:build e2e

package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const broker = "localhost:9092"

// groups has the topics read by each service.
var groups = map[string][]string{
	"order":        {"payments", "restaurants", "deliveries"},
	"payment":      {"orders"},
	"restaurant":   {"orders"},
	"delivery":     {"orders"},
	"notification": {"orders", "deliveries"},
}

func compose(t *testing.T, environment []string, arguments ...string) {
	t.Helper()
	command := exec.CommandContext(t.Context(), "docker", append([]string{"compose"}, arguments...)...)
	command.Dir = "../.."
	command.Env = append(os.Environ(), environment...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("docker compose %v: %v\n%s", arguments, err, output)
	}
}

// configure restarts a service with the variables, until the end of the test.
func configure(t *testing.T, service string, environment ...string) {
	t.Helper()
	up := []string{"up", "--detach", "--no-build", "--no-deps", "--wait", service}
	compose(t, environment, up...)
	t.Cleanup(func() {
		command := exec.Command("docker", append([]string{"compose"}, up...)...) //nolint:noctx // the test context is over
		command.Dir = "../.."
		if output, err := command.CombinedOutput(); err != nil {
			t.Errorf("restore %s: %v\n%s", service, err, output)
		}
	})
}

func paymentDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	address := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword("payment", os.Getenv("PAYMENT_DB_PASSWORD")),
		Host:   "localhost:5432", Path: "payment", RawQuery: "sslmode=disable",
	}
	return testenv.Pool(t, address.String())
}

// money returns how many times the provider charged and refunded each order.
func money(t *testing.T, ids []string) (charges, refunds map[string]int) {
	t.Helper()
	rows, err := paymentDatabase(t).Query(t.Context(),
		"SELECT idempotency_key FROM simulated_provider_operations WHERE approved AND split_part(idempotency_key, ':', 2) = ANY($1)", ids)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	charges, refunds = map[string]int{}, map[string]int{}
	for _, key := range keys {
		operation, id, _ := strings.Cut(key, ":")
		if operation == "charge" {
			charges[id]++
		} else {
			refunds[id]++
		}
	}
	return charges, refunds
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
	testenv.Eventually(t, patience, func() error {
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

func assertNoDeadLetters(t *testing.T) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(broker))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for group, topics := range groups {
		for _, topic := range topics {
			name := topic + "." + group + ".dlq"
			ends, err := kadm.NewClient(client).ListEndOffsets(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			ends.Each(func(end kadm.ListedOffset) {
				if end.Err != nil || end.Offset > 0 {
					t.Errorf("%s has %d messages, %v", name, end.Offset, end.Err)
				}
			})
		}
	}
}

func TestHappyPath(t *testing.T) {
	ids := createOrders(t, 5)
	if got := waitFinal(t, patience, ids); got["delivered"] != 5 {
		t.Fatalf("got %v", got)
	}
}

func TestDeclinedPaymentIsCancelled(t *testing.T) {
	configure(t, "payment", "PAYMENT_DECLINE_RATE=1")
	ids := createOrders(t, 5)
	if got := waitFinal(t, patience, ids); got["cancelled"] != 5 {
		t.Fatalf("got %v", got)
	}
	if charges, refunds := money(t, ids); len(charges) != 0 || len(refunds) != 0 {
		t.Fatalf("charges %v, refunds %v", charges, refunds)
	}
}

func TestEveryEventDeliveredTwice(t *testing.T) {
	configure(t, "restaurant", "RESTAURANT_REJECT_RATE=0.5") // so that there are refunds
	duplicated := duplicateEvents(t)

	ids := createOrders(t, 30)
	statuses := waitFinal(t, patience, ids)
	waitIdle(t)
	if n := duplicated(); n < 2*len(ids) {
		t.Fatalf("only %d events were duplicated", n)
	}

	charges, refunds := money(t, ids)
	for _, id := range ids {
		_, status := request(t, http.MethodGet, "/orders/"+id, "")
		wantRefunds := 0
		if status == "cancelled" {
			wantRefunds = 1
		}
		if charges[id] != 1 || refunds[id] != wantRefunds {
			t.Errorf("%s order %s: %d charges and %d refunds", status, id, charges[id], refunds[id])
		}
	}
	// The provider hides repeated calls, so also check what Payment announced.
	var announced int
	err := paymentDatabase(t).QueryRow(t.Context(), "SELECT count(*) FROM outbox WHERE key = ANY($1)", ids).Scan(&announced)
	if want := len(ids) + statuses["cancelled"]; err != nil || announced != want {
		t.Errorf("Payment announced %d results, want %d, %v", announced, want, err)
	}
	assertNoDeadLetters(t)
	t.Logf("orders by status: %v, duplicated events: %d", statuses, duplicated())
}

// duplicateEvents publishes a copy of every new event until the end of the
// test. The returned function tells how many copies there are.
func duplicateEvents(t *testing.T) (count func() int) {
	t.Helper()
	const mark = "e2e-copy"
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
	done := make(chan struct{})
	copies := make(chan int, 1)
	copies <- 0
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			client.PollFetches(ctx).EachRecord(func(record *kgo.Record) {
				if len(record.Headers) > 0 && record.Headers[0].Key == mark {
					return
				}
				duplicate := &kgo.Record{
					Topic: record.Topic, Partition: record.Partition, Key: record.Key, Value: record.Value,
					Headers: []kgo.RecordHeader{{Key: mark}},
				}
				if err := client.ProduceSync(ctx, duplicate).FirstErr(); err == nil {
					copies <- <-copies + 1
				}
			})
		}
	}()
	t.Cleanup(func() { cancel(); <-done; client.Close() })
	return func() int {
		n := <-copies
		copies <- n
		return n
	}
}

func TestPaymentDownForAMinute(t *testing.T) {
	const outage = 60 * time.Second
	compose(t, nil, "stop", "payment")
	stopped := true
	t.Cleanup(func() {
		if stopped {
			_ = exec.Command("docker", "compose", "start", "payment").Run() //nolint:noctx // the test context is over
		}
	})
	started := time.Now()
	ids := createOrders(t, 10)
	regretted := createOrders(t, 1)[0]
	if _, status := request(t, http.MethodPost, "/orders/"+regretted+"/cancel", ""); status != "cancelled" {
		t.Fatalf("order is %s", status)
	}
	select {
	case <-time.After(outage - time.Since(started)):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	compose(t, nil, "start", "payment")
	stopped = false

	statuses := waitFinal(t, 5*time.Minute, ids)
	t.Logf("%s after Payment came back, orders by status: %v", time.Since(started)-outage, statuses)

	// The charge of the cancelled order was waiting for Payment, and is undone.
	testenv.Eventually(t, patience, func() error {
		charges, refunds := money(t, []string{regretted})
		if charges[regretted] != 1 || refunds[regretted] != 1 {
			return fmt.Errorf("%d charges and %d refunds", charges[regretted], refunds[regretted])
		}
		return nil
	})
	if _, status := request(t, http.MethodGet, "/orders/"+regretted, ""); status != "cancelled" {
		t.Fatalf("order is %s", status)
	}
}

func TestWithoutDriversTheOrderIsRefunded(t *testing.T) {
	configure(t, "delivery", "DRIVER_SEARCH_TIMEOUT=3s")
	configure(t, "simulator", "SIM_DRIVERS=0")
	// The last positions of the drivers who left would still be offered.
	compose(t, nil, "exec", "-T", "redis", "redis-cli", "-e", "flushall")

	ids := createOrders(t, 3)
	if got := waitFinal(t, patience, ids); got["cancelled"] != 3 {
		t.Fatalf("got %v", got)
	}
	testenv.Eventually(t, patience, func() error {
		charges, refunds := money(t, ids)
		if len(charges) != 3 || len(refunds) != 3 {
			return fmt.Errorf("charges %v, refunds %v", charges, refunds)
		}
		return nil
	})
}

// Redis only indexes positions: losing all of it must not strand an order.
func TestFlushingRedisDuringTheDelivery(t *testing.T) {
	// Slow enough to flush before the driver arrives.
	configure(t, "simulator", "SIM_SPEEDUP=8")
	id := createOrders(t, 1)[0]
	testenv.Eventually(t, 3*patience, func() error {
		if _, status := request(t, http.MethodGet, "/orders/"+id, ""); status != "picked_up" {
			return fmt.Errorf("order is %s", status)
		}
		return nil
	})
	compose(t, nil, "exec", "-T", "redis", "redis-cli", "-e", "flushall")
	if _, status := request(t, http.MethodGet, "/orders/"+id, ""); status != "picked_up" {
		t.Fatalf("order was %s by the flush, the test proves nothing", status)
	}
	if got := waitFinal(t, 3*patience, []string{id}); got["delivered"] != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestRedisRefusesClientsWithoutThePassword(t *testing.T) {
	compose(t, nil, "exec", "-T", "redis", "redis-cli", "-e", "ping")
	command := exec.CommandContext(t.Context(), "docker", "compose", "exec", "-T", "-e", "REDISCLI_AUTH=", "redis", "redis-cli", "-e", "ping")
	command.Dir = "../.."
	if output, err := command.CombinedOutput(); err == nil || !strings.Contains(string(output), "NOAUTH") {
		t.Fatalf("got %s, %v, want NOAUTH", output, err)
	}
}
