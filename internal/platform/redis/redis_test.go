package redis_test

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/samuka7abr/larica/internal/platform/redis"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestPasswordIsRequired(t *testing.T) {
	server := testenv.SharedRedis(t)
	if err := server.Client(t).Ping(t.Context()).Err(); err != nil {
		t.Fatalf("right password: %v", err)
	}
	for name, tt := range map[string]struct{ url, want string }{
		"no password":    {"redis://" + server.Address, "NOAUTH"},
		"wrong password": {"redis://:wrong@" + server.Address, "WRONGPASS"},
	} {
		t.Run(name, func(t *testing.T) {
			client := open(t, tt.url)
			if err := client.Ping(t.Context()).Err(); err == nil || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("got %v, want %s", err, tt.want)
			}
		})
	}
}

func TestSharedRedisStartsEmpty(t *testing.T) {
	if err := testenv.SharedRedis(t).Client(t).Set(t.Context(), "key", "value", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if n, err := testenv.SharedRedis(t).Client(t).DBSize(t.Context()).Result(); err != nil || n != 0 {
		t.Fatalf("%d keys, %v", n, err)
	}
}

func TestClientSurvivesAnOutage(t *testing.T) {
	server, err := testenv.StartRedis(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Terminate(context.Background()) })
	if err := server.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	client := server.Client(t) // opens even with the server down
	if err := client.Ping(t.Context()).Err(); err == nil {
		t.Fatal("a stopped server answered")
	}
	if err := server.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, 30*time.Second, func() error { return client.Ping(t.Context()).Err() })
}

func TestCommandsRespectTheDeadline(t *testing.T) {
	// It accepts connections and never answers.
	silent, err := new(net.ListenConfig).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()

	client := open(t, "redis://"+silent.Addr().String())
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := client.Ping(ctx).Err(); err == nil {
		t.Error("a silent server answered")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("took %s", elapsed)
	}
}

func TestInvalidURLKeepsThePasswordSecret(t *testing.T) {
	for _, url := range []string{"", "http://:hunter2@redis", "redis://:hunter2@redis:port", "redis://:hunter2/@redis:6379"} {
		client, err := redis.Open(url)
		if err == nil {
			_ = client.Close()
			t.Errorf("%q: accepted", url)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the password: %v", err)
		}
	}
}

func open(t *testing.T, url string) *goredis.Client {
	t.Helper()
	client, err := redis.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
