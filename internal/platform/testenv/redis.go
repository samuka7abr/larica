package testenv

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/samuka7abr/larica/internal/platform/redis"
)

const redisImage = "redis:8.12.2-alpine"

// Redis is a server started by the same script as the local environment. It
// keeps its address when restarted, but not its data.
type Redis struct {
	Address   string
	password  string
	container testcontainers.Container
}

// StartRedis starts a server of its own, for tests that stop it.
func StartRedis(ctx context.Context) (*Redis, error) {
	address, err := freeAddress(ctx)
	if err != nil {
		return nil, err
	}
	password := rand.Text()
	server, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:              redisImage,
			Entrypoint:         []string{"/bin/sh", "/start.sh"},
			ExposedPorts:       []string{"6379/tcp"},
			HostConfigModifier: bind("6379/tcp", address),
			Env:                map[string]string{"REDISCLI_AUTH": password},
			Files: []testcontainers.ContainerFile{{
				HostFilePath:      filepath.Join(repositoryRoot(), "compose", "redis", "start.sh"),
				ContainerFilePath: "/start.sh",
				FileMode:          0o755,
			}},
			WaitingFor: wait.ForAll(
				wait.ForLog("Ready to accept connections"),
				wait.ForListeningPort("6379/tcp"),
			),
		},
		Started: true,
	})
	if err != nil {
		return nil, fmt.Errorf("start redis: %w", err)
	}
	return &Redis{Address: address.String(), password: password, container: server}, nil
}

// URL returns the connection string, with the password.
func (r *Redis) URL() string {
	u := url.URL{Scheme: "redis", User: url.UserPassword("", r.password), Host: r.Address}
	return u.String()
}

// Stop takes the server down and loses its data.
func (r *Redis) Stop(ctx context.Context) error {
	timeout := 10 * time.Second
	return r.container.Stop(ctx, &timeout)
}

// Start brings back a stopped server, at the same address.
func (r *Redis) Start(ctx context.Context) error { return r.container.Start(ctx) }

// Terminate removes the container.
func (r *Redis) Terminate(ctx context.Context) error { return r.container.Terminate(ctx) }

// Client opens a client that is closed at the end of the test.
func (r *Redis) Client(t testing.TB) *goredis.Client {
	t.Helper()
	client, err := redis.Open(r.URL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

var sharedRedis = sync.OnceValues(func() (*Redis, error) { return StartRedis(context.Background()) })

// SharedRedis empties the server shared by the tests of a package. The keys
// have fixed names, so tests that use it cannot run in parallel.
func SharedRedis(t testing.TB) *Redis {
	t.Helper()
	server, err := sharedRedis()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Client(t).FlushAll(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	return server
}
