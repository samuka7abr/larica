package grpcapi

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery"
	"github.com/samuka7abr/larica/internal/platform/rpc"
)

// MaxConnectionAge makes the drivers connect again from time to time, so that
// they spread over the instances that exist by then.
const MaxConnectionAge = 5 * time.Minute

// KeepAlive ends the connections that are too old, and those of drivers who
// disappeared without a word.
func KeepAlive(maxAge time.Duration) grpc.ServerOption {
	return grpc.KeepaliveParams(keepalive.ServerParameters{
		MaxConnectionAge: maxAge,
		// The calls in progress have this long to finish. A stream never does.
		MaxConnectionAgeGrace: 3 * time.Second,
		Time:                  30 * time.Second,
		Timeout:               10 * time.Second,
	})
}

type trackStream = grpc.BidiStreamingServer[deliveryv1.TrackRequest, deliveryv1.TrackResponse]

// Track handles the pings one at a time. A driver who sends them too fast, or
// does not read the answers, only delays their own stream.
func (a *api) Track(stream trackStream) error {
	ctx, driverID := stream.Context(), rpc.Subject(stream.Context())
	connection := a.tracker.Connect(driverID)
	defer connection.Close()
	pings, ended := receive(ctx, stream)
	var sent *told // nil until the first answer
	for {
		current, known, refreshed := a.tracker.Assignment(driverID)
		if news := tell(current); known && (sent == nil || *sent != news) {
			if err := stream.Send(trackResponse(current)); err != nil {
				return err
			}
			sent = &news
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case err := <-ended:
			return err
		case <-refreshed:
		case ping := <-pings:
			connection.Ping(ctx, position(ping))
		}
	}
}

// receive reads in the background, because a blocked Recv does not notice the
// end of ctx. It stops when the method returns.
func receive(ctx context.Context, stream trackStream) (<-chan *deliveryv1.TrackRequest, <-chan error) {
	pings, ended := make(chan *deliveryv1.TrackRequest), make(chan error, 1)
	go func() {
		for {
			ping, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				err = nil // the driver has finished
			} else if err == nil {
				select {
				case pings <- ping:
					continue
				case <-ctx.Done():
					return
				}
			}
			ended <- err
			return
		}
	}()
	return pings, ended
}

// position returns the zero value, which is refused, when something is missing.
// A missing point would become a real place in the ocean.
func position(ping *deliveryv1.TrackRequest) delivery.Position {
	if ping.GetLocation() == nil || !ping.GetRecordedAt().IsValid() {
		return delivery.Position{}
	}
	return delivery.Position{
		Location:   delivery.Location{Latitude: ping.GetLocation().GetLatitude(), Longitude: ping.GetLocation().GetLongitude()},
		RecordedAt: ping.GetRecordedAt().AsTime(),
	}
}

// told is what can change in what a driver is told: everything else in an
// assignment is fixed by its delivery. It is the zero value without one.
type told struct {
	delivery uuid.UUID
	pickedUp bool
}

func tell(d delivery.Delivery) told {
	if !d.Active() {
		return told{}
	}
	return told{delivery: d.ID, pickedUp: d.Status == delivery.StatusPickedUp}
}

func trackResponse(d delivery.Delivery) *deliveryv1.TrackResponse {
	if !d.Active() {
		return &deliveryv1.TrackResponse{}
	}
	return &deliveryv1.TrackResponse{Assignment: &deliveryv1.Assignment{
		DeliveryId:     d.ID.String(),
		OrderId:        d.OrderID.String(),
		Pickup:         point(d.Pickup),
		Dropoff:        point(d.Dropoff.Location),
		DropoffAddress: d.Dropoff.Text,
		PickedUp:       d.Status == delivery.StatusPickedUp,
	}}
}

func point(l delivery.Location) *commonv1.GeoPoint {
	return &commonv1.GeoPoint{Latitude: l.Latitude, Longitude: l.Longitude}
}
