package app

import (
	"context"
	"log/slog"
	"sync"
)

// outage logs only when something stops or starts answering. It is safe for
// concurrent use.
type outage struct {
	lost, back string

	mu   sync.Mutex
	down bool
}

func (o *outage) report(ctx context.Context, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ctx.Err() != nil || o.down == (err != nil) {
		return
	}
	o.down = err != nil
	if o.down {
		slog.WarnContext(ctx, o.lost, "error", err)
	} else {
		slog.InfoContext(ctx, o.back)
	}
}
