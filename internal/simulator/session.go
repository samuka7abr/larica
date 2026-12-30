package simulator

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/simulator/routes"
)

const (
	// tokenLifetime is longer than any stream: Delivery closes connections
	// after a few minutes, and each new stream or call has a new token.
	tokenLifetime = time.Hour
	callTimeout   = 5 * time.Second
	minRetry      = 100 * time.Millisecond
	maxRetry      = 10 * time.Second
)

// worker drives one driver until ctx is done.
type worker struct {
	*driver
	config Config
	client deliveryv1.DriverServiceClient
	// next is when to send the next ping. Each driver keeps its own phase.
	next time.Time
}

func (w *worker) run(ctx context.Context) {
	retry := backoff.Exponential{Min: minRetry, Max: maxRetry}
	for {
		err := w.track(ctx, func() { retry = backoff.Exponential{Min: minRetry, Max: maxRetry} })
		if ctx.Err() != nil {
			return
		}
		// Unavailable is what a restart and an old connection look like.
		level := slog.LevelWarn
		if status.Code(err) == codes.Unavailable {
			level = slog.LevelDebug
		}
		slog.Log(ctx, level, "stream ended", "driver_id", w.id, "error", err)
		if backoff.Wait(ctx, retry.Next()) != nil {
			return
		}
	}
}

// authorize issues a token for one stream or call.
func (w *worker) authorize(ctx context.Context) (context.Context, error) {
	token, err := w.config.Tokens.Issue(w.id, tokenLifetime)
	if err != nil {
		return nil, err
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), nil
}

// track sends positions and follows the assignments while the stream lasts.
func (w *worker) track(ctx context.Context, connected func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	authorized, err := w.authorize(ctx)
	if err != nil {
		return err
	}
	stream, err := w.client.Track(authorized)
	if err != nil {
		return err
	}
	assignments, ended := make(chan *delivery), make(chan error, 1)
	go func() {
		for {
			response, err := stream.Recv()
			if err != nil {
				ended <- err
				return
			}
			select {
			case assignments <- assignment(response.GetAssignment()):
			case <-ctx.Done():
				ended <- ctx.Err()
				return
			}
		}
	}()

	w.heard = false // the last pings may have been lost
	online := false
	defer func() {
		if online {
			connectedGauge.Dec()
		}
	}()
	// Ticks missed while disconnected are skipped.
	if late := w.config.Now().Sub(w.next); late > 0 {
		w.next = w.next.Add((late/w.config.Interval + 1) * w.config.Interval)
	}
	timer := time.NewTimer(w.next.Sub(w.config.Now()))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			return err
		case assignment := <-assignments:
			if !online {
				online = true
				connectedGauge.Inc()
				connected()
			}
			w.assign(assignment, w.config.Now())
		case <-timer.C:
			now := w.config.Now()
			position := w.position(now)
			err := stream.Send(&deliveryv1.TrackRequest{
				Location:   &commonv1.GeoPoint{Latitude: position.Latitude, Longitude: position.Longitude},
				RecordedAt: timestamppb.New(now),
			})
			if err != nil {
				continue // Recv has the reason, and ends the loop
			}
			pingsCounter.Inc()
			// Confirm only after a ping from the destination had time to
			// arrive, or Delivery would not notice that the driver got close.
			heard := w.heard
			w.heard = w.arrived(now)
			if heard && w.delivery != nil {
				w.confirm(ctx)
			}
			w.next = w.next.Add(w.config.Interval)
			timer.Reset(w.next.Sub(w.config.Now()))
		}
	}
}

// assignment returns what Delivery said, or nil if it is nothing to do.
func assignment(a *deliveryv1.Assignment) *delivery {
	if a.GetDeliveryId() == "" {
		return nil
	}
	point := func(p *commonv1.GeoPoint) routes.Point {
		return routes.Point{Latitude: p.GetLatitude(), Longitude: p.GetLongitude()}
	}
	return &delivery{
		id: a.GetDeliveryId(), orderID: a.GetOrderId(), pickedUp: a.GetPickedUp(),
		pickup: point(a.GetPickup()), dropoff: point(a.GetDropoff()),
	}
}

// confirm tells Delivery that the driver picked up, or delivered. Both can be
// repeated, so a call that failed is made again at the next tick.
func (w *worker) confirm(ctx context.Context) {
	current := w.delivery
	call := "pickup"
	if current.pickedUp {
		call = "delivery"
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ctx, err := w.authorize(ctx)
	if err == nil && current.pickedUp {
		_, err = w.client.ConfirmDelivery(ctx, &deliveryv1.ConfirmDeliveryRequest{DeliveryId: current.id})
	} else if err == nil {
		_, err = w.client.ConfirmPickup(ctx, &deliveryv1.ConfirmPickupRequest{DeliveryId: current.id})
	}
	code := status.Code(err)
	confirmationsCounter.WithLabelValues(call, code.String()).Inc()
	log := slog.With("call", call, "driver_id", w.id, "delivery_id", current.id, "order_id", current.orderID)
	switch code {
	case codes.OK:
		log.InfoContext(ctx, "confirmed")
		if current.pickedUp {
			w.settle(w.config.Now())
		} else {
			w.pickedUp(w.config.Now())
		}
	case codes.FailedPrecondition, codes.NotFound:
		log.InfoContext(ctx, "delivery is no longer of this driver", "error", err)
		w.settle(w.config.Now())
	default:
		log.WarnContext(ctx, "confirmation failed", "error", err)
	}
}
