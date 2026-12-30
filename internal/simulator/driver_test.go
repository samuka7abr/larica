package simulator

import (
	"context"
	"io"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/simulator/routes"
)

// broken is a stream that the server ended with an assignment still to be read.
type broken struct {
	grpc.BidiStreamingClient[deliveryv1.TrackRequest, deliveryv1.TrackResponse]
	sent     chan struct{}
	received bool
}

func (b *broken) Send(*deliveryv1.TrackRequest) error {
	close(b.sent)
	return io.EOF // as gRPC does: Recv has the reason
}

func (b *broken) Recv() (*deliveryv1.TrackResponse, error) {
	<-b.sent
	if !b.received {
		b.received = true
		return &deliveryv1.TrackResponse{}, nil
	}
	return nil, status.Error(codes.Unavailable, "gone")
}

type brokenClient struct {
	deliveryv1.DriverServiceClient
}

func (brokenClient) Track(context.Context, ...grpc.CallOption) (deliveryv1.DriverService_TrackClient, error) {
	return &broken{sent: make(chan struct{})}, nil
}

func TestFailedPingDoesNotHangTheDriver(t *testing.T) {
	tokens, err := auth.NewTokens("a secret of at least thirty-two bytes", auth.Driver, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	w := &worker{
		driver: &driver{id: "ana", path: []routes.Point{{}}, since: time.Now()},
		config: Config{Tokens: tokens, Now: time.Now, Interval: time.Second},
		client: brokenClient{},
		next:   time.Now(),
	}
	ended := make(chan error, 1)
	go func() { ended <- w.track(t.Context(), func() {}) }()
	select {
	case err := <-ended:
		if status.Code(err) != codes.Unavailable {
			t.Errorf("stream ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the driver is stuck")
	}
}
