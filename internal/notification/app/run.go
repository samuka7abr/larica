package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/samuka7abr/larica/internal/platform/backoff"
)

const (
	// An idle loop looks this often, which bounds how late a notice leaves.
	idleWait = 100 * time.Millisecond
	// Orders sent at the same time, so that a slow one does not hold the rest.
	concurrency = 4
)

// Run sends until ctx is done.
func (s *Sender) Run(ctx context.Context) error {
	var loops sync.WaitGroup
	for range concurrency {
		loops.Go(func() { s.loop(ctx) })
	}
	loops.Wait()
	return ctx.Err()
}

func (s *Sender) loop(ctx context.Context) {
	failing := false
	for {
		found, err := s.SendNext(ctx)
		if ctx.Err() != nil {
			return
		}
		// Once per outage, not once per try.
		if err != nil && !failing {
			slog.ErrorContext(ctx, "sending failed, trying again", "error", err)
		}
		failing = err != nil
		if found && !failing {
			continue
		}
		if backoff.Wait(ctx, idleWait) != nil {
			return
		}
	}
}
