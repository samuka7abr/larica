// Package grpcapi exposes the Delivery service to drivers.
package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery/app"
	"github.com/samuka7abr/larica/internal/delivery/domain"
	"github.com/samuka7abr/larica/internal/platform/rpc"
)

// Register returns what rpc.Serve needs. The tokens must be those of drivers.
func Register(service *app.Service, tracker *app.Tracker) func(grpc.ServiceRegistrar) {
	return func(registrar grpc.ServiceRegistrar) {
		deliveryv1.RegisterDriverServiceServer(registrar, &api{service: service, tracker: tracker})
	}
}

type api struct {
	deliveryv1.UnimplementedDriverServiceServer
	service *app.Service
	tracker *app.Tracker
}

func (a *api) ConfirmPickup(ctx context.Context, request *deliveryv1.ConfirmPickupRequest) (*deliveryv1.ConfirmPickupResponse, error) {
	if err := confirm(ctx, request.GetDeliveryId(), a.service.ConfirmPickup); err != nil {
		return nil, err
	}
	return &deliveryv1.ConfirmPickupResponse{}, nil
}

func (a *api) ConfirmDelivery(ctx context.Context, request *deliveryv1.ConfirmDeliveryRequest) (*deliveryv1.ConfirmDeliveryResponse, error) {
	if err := confirm(ctx, request.GetDeliveryId(), a.service.ConfirmDelivery); err != nil {
		return nil, err
	}
	return &deliveryv1.ConfirmDeliveryResponse{}, nil
}

func confirm(ctx context.Context, deliveryID string, action func(ctx context.Context, driverID string, deliveryID uuid.UUID) error) error {
	id, err := uuid.Parse(deliveryID)
	if err != nil {
		return failure(ctx, deliveryID, domain.ErrNotFound)
	}
	return failure(ctx, deliveryID, action(ctx, rpc.Subject(ctx), id))
}

func failure(ctx context.Context, deliveryID string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, domain.ErrWrongStatus):
		return status.Error(codes.FailedPrecondition, err.Error())
	case ctx.Err() != nil: // the driver is gone
		return status.FromContextError(ctx.Err()).Err()
	default:
		slog.ErrorContext(ctx, "call failed", "delivery_id", deliveryID, "error", err)
		return status.Error(codes.Internal, "internal error")
	}
}
