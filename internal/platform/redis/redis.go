// Package redis opens connections to Redis.
package redis

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/redis/go-redis/v9"
)

func init() { redis.SetLogger(logger{}) }

// logger replaces the plain text that the library writes to stderr.
type logger struct{}

func (logger) Printf(ctx context.Context, format string, values ...any) {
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
	return redis.NewClient(options), nil
}
