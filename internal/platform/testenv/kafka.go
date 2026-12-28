package testenv

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

const kafkaImage = "apache/kafka:4.1.0"

// Kafka is a single broker that keeps its address and data when restarted.
type Kafka struct {
	Broker    string
	container testcontainers.Container
}

// StartKafka starts a broker of its own, for tests that stop it.
func StartKafka(ctx context.Context) (*Kafka, error) {
	// The broker announces its own address, so the port must be known first.
	address, err := freeAddress(ctx)
	if err != nil {
		return nil, err
	}
	broker, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        kafkaImage,
			ExposedPorts: []string{"9092/tcp"},
			HostConfigModifier: func(host *container.HostConfig) {
				host.PortBindings = network.PortMap{
					network.MustParsePort("9092/tcp"): {{HostIP: address.Addr(), HostPort: fmt.Sprint(address.Port())}},
				}
			},
			Env: map[string]string{
				"KAFKA_NODE_ID":                                  "1",
				"KAFKA_PROCESS_ROLES":                            "broker,controller",
				"KAFKA_CONTROLLER_QUORUM_VOTERS":                 "1@localhost:9093",
				"KAFKA_CONTROLLER_LISTENER_NAMES":                "CONTROLLER",
				"KAFKA_LISTENERS":                                "PLAINTEXT://:9092,CONTROLLER://:9093",
				"KAFKA_ADVERTISED_LISTENERS":                     "PLAINTEXT://" + address.String(),
				"KAFKA_LISTENER_SECURITY_PROTOCOL_MAP":           "PLAINTEXT:PLAINTEXT,CONTROLLER:PLAINTEXT",
				"KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR":         "1",
				"KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR": "1",
				"KAFKA_TRANSACTION_STATE_LOG_MIN_ISR":            "1",
				"KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS":         "0",
				"KAFKA_AUTO_CREATE_TOPICS_ENABLE":                "false",
			},
			WaitingFor: wait.ForLog("Kafka Server started").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return nil, fmt.Errorf("start kafka: %w", err)
	}
	return &Kafka{Broker: address.String(), container: broker}, nil
}

func freeAddress(ctx context.Context) (netip.AddrPort, error) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("find a free port: %w", err)
	}
	defer func() { _ = listener.Close() }()
	return netip.ParseAddrPort(listener.Addr().String())
}

// Stop takes the broker down, keeping its data.
func (k *Kafka) Stop(ctx context.Context) error {
	timeout := 10 * time.Second
	return k.container.Stop(ctx, &timeout)
}

// Start brings back a stopped broker.
func (k *Kafka) Start(ctx context.Context) error { return k.container.Start(ctx) }

// Terminate removes the container.
func (k *Kafka) Terminate(ctx context.Context) error { return k.container.Terminate(ctx) }

var sharedKafka = sync.OnceValues(func() (*Kafka, error) { return StartKafka(context.Background()) })

// SharedKafka returns the broker shared by the tests of a package.
func SharedKafka(t testing.TB) *Kafka {
	t.Helper()
	broker, err := sharedKafka()
	if err != nil {
		t.Fatal(err)
	}
	return broker
}

// Client opens a client that is closed at the end of the test.
func (k *Kafka) Client(t testing.TB, options ...kgo.Opt) *kgo.Client {
	t.Helper()
	client, err := kgo.NewClient(append([]kgo.Opt{kgo.SeedBrokers(k.Broker)}, options...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

// CreateTopics ignores the topics that already exist.
func (k *Kafka) CreateTopics(t testing.TB, names ...string) {
	t.Helper()
	created, err := kadm.NewClient(k.Client(t)).CreateTopics(t.Context(), 3, 1, nil, names...)
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range created.Sorted() {
		if topic.Err != nil && !strings.Contains(topic.Err.Error(), "TOPIC_ALREADY_EXISTS") {
			t.Fatal(topic.Err)
		}
	}
}

// Topic creates a topic with a name that no other test uses.
func (k *Kafka) Topic(t testing.TB) string {
	t.Helper()
	name := "test-" + strings.ToLower(rand.Text())
	k.CreateTopics(t, name)
	return name
}
