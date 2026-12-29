//go:build kind

package e2e_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/platform/auth"
)

func token(t *testing.T, secret string, audience auth.Audience, issuedAt time.Time) string {
	t.Helper()
	tokens, err := auth.NewTokens(secret, audience, func() time.Time { return issuedAt })
	if err != nil {
		t.Fatal(err)
	}
	signed, err := tokens.Issue(customer, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// call returns the status and the body of a request with the token, if any.
func call(t *testing.T, path, bearer string) (int, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, api+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(body)
}

// The messages that start with "Jwt" are of Envoy, so these requests never
// reached order, which answers in JSON.
func TestGatewayRefusesRequestsWithoutAValidToken(t *testing.T) {
	secret, now := os.Getenv("JWT_SECRET"), time.Now()
	for name, bearer := range map[string]string{
		"no token":         "",
		"not a token":      "abc",
		"another secret":   token(t, strings.Repeat("x", 32), auth.Customer, now),
		"of a driver":      token(t, secret, auth.Driver, now),
		"expired an hour":  token(t, secret, auth.Customer, now.Add(-2*time.Hour)),
		"of a restaurant":  token(t, secret, auth.Restaurant, now),
		"between services": token(t, secret, auth.Service, now),
	} {
		t.Run(name, func(t *testing.T) {
			status, body := call(t, "/orders/"+uuid.NewString(), bearer)
			if (status != http.StatusUnauthorized && status != http.StatusForbidden) || !strings.Contains(body, "Jwt") {
				t.Errorf("got %d %q, want a refusal by the gateway", status, body)
			}
		})
	}
}

func TestOnlyTheOrdersAreReachableFromOutside(t *testing.T) {
	valid := token(t, os.Getenv("JWT_SECRET"), auth.Customer, time.Now())
	if status, body := call(t, "/orders/"+uuid.NewString(), valid); status != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Errorf("got %d %q, want order to answer that there is no such order", status, body)
	}
	for _, path := range []string{"/metrics", "/healthz", "/readyz", "/"} {
		if status, body := call(t, path, valid); status != http.StatusNotFound || body != "" {
			t.Errorf("%s: got %d %q, want the gateway to have no route", path, status, body)
		}
	}
}

// The menus are public, and the orders of a restaurant are only of its owner.
func TestGatewayRoutesTheRestaurant(t *testing.T) {
	secret, now := os.Getenv("JWT_SECRET"), time.Now()
	for _, path := range []string{"/restaurants", "/restaurants/burger-house/menu"} {
		if status, body := call(t, path, ""); status != http.StatusOK {
			t.Errorf("%s without a token got %d %q", path, status, body)
		}
	}
	const orders = "/restaurants/burger-house/orders"
	for name, bearer := range map[string]string{"no token": "", "of a customer": token(t, secret, auth.Customer, now)} {
		status, body := call(t, orders, bearer)
		if (status != http.StatusUnauthorized && status != http.StatusForbidden) || !strings.Contains(body, "Jwt") {
			t.Errorf("%s: got %d %q, want a refusal by the gateway", name, status, body)
		}
	}
	// The subject is not the restaurant of the path, so it does not exist to it:
	// the answer is of the service, past the gateway.
	if status, body := call(t, orders, token(t, secret, auth.Restaurant, now)); status != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Errorf("with a token of another restaurant got %d %q", status, body)
	}
}

// The page is public, and the stream of an order is only of its customer.
func TestGatewayRoutesTheTracking(t *testing.T) {
	secret, now := os.Getenv("JWT_SECRET"), time.Now()
	if status, body := call(t, "/tracking/", ""); status != http.StatusOK || !strings.Contains(body, "<html") {
		t.Errorf("the page without a token got %d %q", status, body)
	}
	stream := "/tracking/orders/" + uuid.NewString()
	for name, bearer := range map[string]string{"no token": "", "of a driver": token(t, secret, auth.Driver, now)} {
		status, body := call(t, stream, bearer)
		if (status != http.StatusUnauthorized && status != http.StatusForbidden) || !strings.Contains(body, "Jwt") {
			t.Errorf("%s: got %d %q, want a refusal by the gateway", name, status, body)
		}
	}
	if status, body := call(t, stream, token(t, secret, auth.Customer, now)); status != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Errorf("got %d %q, want realtime to answer that there is no such order", status, body)
	}
}

// drivers returns a client of Delivery through the gateway, and a context with
// the token, if any.
func drivers(t *testing.T, bearer string) (deliveryv1.DriverServiceClient, context.Context) {
	t.Helper()
	connection, err := grpc.NewClient(strings.TrimPrefix(api, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	ctx := t.Context()
	if bearer != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+bearer)
	}
	return deliveryv1.NewDriverServiceClient(connection), ctx
}

func TestGatewayRefusesDriversWithoutAValidToken(t *testing.T) {
	secret, now := os.Getenv("JWT_SECRET"), time.Now()
	request := &deliveryv1.ConfirmPickupRequest{DeliveryId: uuid.NewString()}
	for name, bearer := range map[string]string{"no token": "", "of a customer": token(t, secret, auth.Customer, now)} {
		client, ctx := drivers(t, bearer)
		_, err := client.ConfirmPickup(ctx, request)
		got := status.Convert(err)
		if (got.Code() != codes.Unauthenticated && got.Code() != codes.PermissionDenied) || !strings.Contains(got.Message(), "Jwt") {
			t.Errorf("%s: got %v, want a refusal by the gateway", name, err)
		}
	}
	client, ctx := drivers(t, token(t, secret, auth.Driver, now))
	if _, err := client.ConfirmPickup(ctx, request); status.Code(err) != codes.NotFound {
		t.Errorf("got %v, want delivery to answer that there is no such delivery", err)
	}
}

// Envoy gives 15 s to a request by default. The driver sends no position, so no
// order is given to them.
func TestGatewayKeepsTheStreamOfADriverOpen(t *testing.T) {
	client, ctx := drivers(t, token(t, os.Getenv("JWT_SECRET"), auth.Driver, time.Now()))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer time.AfterFunc(20*time.Second, cancel).Stop()
	stream, err := client.Track(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = stream.Recv()
	}
	// Canceled is the end that the test gave it: any other came from outside.
	if status.Code(err) != codes.Canceled || ctx.Err() == nil {
		t.Errorf("the stream ended with %v", err)
	}
}
