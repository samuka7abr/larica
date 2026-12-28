package main

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/auth"
)

func TestIssue(t *testing.T) {
	secret := rand.Text() + rand.Text()
	for name, tt := range map[string]struct {
		arguments []string
		audience  auth.Audience
		subject   string
	}{
		"default":    {nil, auth.Customer, "alice"},
		"customer":   {[]string{"-customer", "bob"}, auth.Customer, "bob"},
		"driver":     {[]string{"-driver", "driver-1"}, auth.Driver, "driver-1"},
		"restaurant": {[]string{"-restaurant", "burger-house"}, auth.Restaurant, "burger-house"},
	} {
		t.Run(name, func(t *testing.T) {
			token, err := issue(tt.arguments, secret)
			if err != nil {
				t.Fatal(err)
			}
			tokens, err := auth.NewTokens(secret, tt.audience, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			if subject, err := tokens.Verify(token); err != nil || subject != tt.subject {
				t.Fatalf("got %q, %v", subject, err)
			}
		})
	}
}
