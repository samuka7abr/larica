package app

import (
	"context"
	"log/slog"
)

// outage logs only when something stops or starts answering. It is not safe for
// concurrent use.
type outage struct {
	lost, back string
	down       bool
}

func (o *outage) report(ctx context.Context, err error) {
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
