package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/service"
)

func TestRunAllStopsTheOthersAndReturnsTheFirstError(t *testing.T) {
	broken := errors.New("broken")
	stopped := false
	err := service.RunAll(t.Context(),
		func(context.Context) error { return broken },
		func(ctx context.Context) error { <-ctx.Done(); stopped = true; return ctx.Err() },
	)
	if !errors.Is(err, broken) || !stopped {
		t.Fatalf("got %v, stopped = %v", err, stopped)
	}
}
