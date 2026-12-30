package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/samuka7abr/larica/internal/platform/service"
)

const (
	// An idle loop looks this often, which bounds how late a notice leaves.
	idleWait = 100 * time.Millisecond
	// Orders sent at the same time, so that a slow one does not hold the rest.
	concurrency = 4
)

// Wake makes one idle loop look for notices now.
func (s *Sender) Wake() { s.wake.Set() }

// Run sends until ctx is done.
func (s *Sender) Run(ctx context.Context) error {
	loops := make([]func(context.Context) error, concurrency)
	for i := range loops {
		loops[i] = s.loop
	}
	return service.RunAll(ctx, loops...)
}

func (s *Sender) loop(ctx context.Context) error {
	failing := false
	for {
		found, err := s.SendNext(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Once per outage, not once per try.
		if err != nil && !failing {
			slog.ErrorContext(ctx, "sending failed, trying again", "error", err)
		}
		failing = err != nil
		if found && !failing {
			continue
		}
		if err := s.wake.Wait(ctx, idleWait); err != nil {
			return err
		}
	}
}
