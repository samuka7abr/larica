//go:build kind

package e2e_test

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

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
