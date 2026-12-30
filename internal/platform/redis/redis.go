// Package redis opens connections to Redis.
package redis

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

func init() { redis.SetLogger(logger{last: new(atomic.Int64)}) }

// logInterval limits the library, which complains of an outage once for each
// connection that it cannot open. Whoever calls it gets every error.
const logInterval = 10 * time.Second

// logger replaces the plain text that the library writes to stderr.
type logger struct{ last *atomic.Int64 }

func (l logger) Printf(ctx context.Context, format string, values ...any) {
	last, now := l.last.Load(), time.Now().UnixNano()
	if now-last < int64(logInterval) || !l.last.CompareAndSwap(last, now) {
		return
	}
	slog.WarnContext(ctx, fmt.Sprintf(format, values...))
}

// Open returns a client that connects when it is first used. It does not check
// that the server answers, because every service must work without Redis.
func Open(url string) (*redis.Client, error) {
	options, err := redis.ParseURL(url)
	if err != nil {
		// The cause may show the password.
		return nil, errors.New("invalid Redis URL, want redis://:password@host:port")
	}
	options.ContextTimeoutEnabled = true // off by default
	// Nothing here uses what RESP3 adds, and its push notifications cost CPU on
	// every command.
	options.Protocol = 2
	return redis.NewClient(options), nil
}
