// Package rpc serves gRPC to clients that have a token.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/service"
	"github.com/samuka7abr/larica/internal/platform/telemetry"
)

// Verifier tells who a valid token stands for.
type Verifier interface {
	Session(token string) (auth.Session, error)
}

type subjectKey struct{}

// Subject returns who is calling. It is never empty inside a method.
func Subject(ctx context.Context) string {
	subject, _ := ctx.Value(subjectKey{}).(string)
	return subject
}

// Serve serves the registered methods until ctx is done, then waits for the
// calls in progress. It calls ready when the port accepts connections.
//
// The context of a stream ends with ctx, or when the token expires, and its
// method must return then. A blocked Recv does not notice it.
func Serve(ctx context.Context, address string, tokens Verifier, register func(grpc.ServiceRegistrar), ready func(), options ...grpc.ServerOption) error {
	streams := map[string]bool{}
	server := grpc.NewServer(append([]grpc.ServerOption{
		grpc.StatsHandler(telemetry.GRPCHandler(func(method string) bool { return !streams[method] })),
		grpc.ChainUnaryInterceptor(authenticateUnary(tokens)),
		grpc.ChainStreamInterceptor(authenticateStream(tokens), endWith(ctx)),
	}, options...)...)
	register(server)
	for name, info := range server.GetServiceInfo() {
		for _, method := range info.Methods {
			streams["/"+name+"/"+method.Name] = method.IsClientStream || method.IsServerStream
		}
	}

	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("serve gRPC: %w", err)
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	ready()

	select {
	case err := <-failed:
		return fmt.Errorf("serve gRPC: %w", err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), service.ShutdownTimeout)
	defer cancel()
	drained := make(chan struct{})
	go func() { defer close(drained); server.GracefulStop() }()
	select {
	case <-drained:
		return nil
	case <-shutdown.Done():
		server.Stop()
		return fmt.Errorf("shut down gRPC: %w", shutdown.Err())
	}
}

func authenticateUnary(tokens Verifier) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		ctx, _, err := authenticate(ctx, tokens)
		if err != nil {
			return nil, err
		}
		return next(ctx, request)
	}
}

func authenticateStream(tokens Verifier) grpc.StreamServerInterceptor {
	return func(server any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		ctx, expiresAt, err := authenticate(stream.Context(), tokens)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithDeadline(ctx, expiresAt)
		defer cancel()
		err = next(server, streamWith{stream, ctx})
		switch ended := stream.Context().Err(); {
		case ended != nil && err == nil:
			// The deadline of the client runs here too, and can fire first. A
			// nil answer would then reach the client as a stream that ended well.
			return status.FromContextError(ended).Err()
		case ended == nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			return status.Error(codes.Unauthenticated, "the token has expired")
		}
		return err
	}
}

func authenticate(ctx context.Context, tokens Verifier) (context.Context, time.Time, error) {
	var header string
	if values := metadata.ValueFromIncomingContext(ctx, "authorization"); len(values) == 1 {
		header = values[0]
	}
	scheme, token, _ := strings.Cut(header, " ")
	session, err := tokens.Session(token)
	if err != nil || !strings.EqualFold(scheme, "Bearer") {
		return nil, time.Time{}, status.Error(codes.Unauthenticated, "a valid bearer token is required")
	}
	return context.WithValue(ctx, subjectKey{}, session.Subject), session.ExpiresAt, nil
}

// endWith keeps the open streams from using up the time to shut down. The
// client is told to connect again.
func endWith(serving context.Context) grpc.StreamServerInterceptor {
	return func(server any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		ctx, cancel := context.WithCancel(stream.Context())
		defer cancel()
		defer context.AfterFunc(serving, cancel)()
		err := next(server, streamWith{stream, ctx})
		if serving.Err() != nil {
			return status.Error(codes.Unavailable, "the server is stopping")
		}
		return err
	}
}

type streamWith struct {
	grpc.ServerStream
	ctx context.Context
}

func (s streamWith) Context() context.Context { return s.ctx }
