package auth_test

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/samuka7abr/larica/internal/platform/auth"
)

var now = time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

func newTokens(t *testing.T, secret string, audience auth.Audience) *auth.Tokens {
	t.Helper()
	tokens, err := auth.NewTokens(secret, audience, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func TestVerify(t *testing.T) {
	secret := rand.Text() + rand.Text()
	tokens := newTokens(t, secret, auth.Customer)
	token, err := tokens.Issue("alice", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if subject, err := tokens.Verify(token); err != nil || subject != "alice" {
		t.Fatalf("got %q, %v", subject, err)
	}
	if session, err := tokens.Session(token); err != nil || session.Subject != "alice" || !session.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("got %+v, %v", session, err)
	}

	sign := func(method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
		all := jwt.MapClaims{"iss": "larica-dev", "aud": "larica", "sub": "alice", "exp": now.Add(time.Hour).Unix()}
		for name, value := range claims {
			all[name] = value
		}
		signed, err := jwt.NewWithClaims(method, all).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	hs256, key := jwt.SigningMethodHS256, []byte(secret)
	if _, err := tokens.Verify(sign(hs256, key, nil)); err != nil {
		t.Fatalf("the reference token is not valid: %v", err)
	}
	refused := map[string]string{
		"empty":          "",
		"garbage":        "a.b.c",
		"other secret":   sign(hs256, []byte(strings.Repeat("x", 32)), nil),
		"no signature":   sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, nil),
		"other method":   sign(jwt.SigningMethodHS512, key, nil),
		"expired":        sign(hs256, key, jwt.MapClaims{"exp": now.Add(-time.Second).Unix()}),
		"no expiration":  sign(hs256, key, jwt.MapClaims{"exp": nil}),
		"other issuer":   sign(hs256, key, jwt.MapClaims{"iss": "someone"}),
		"other audience": sign(hs256, key, jwt.MapClaims{"aud": "someone"}),
		"no audience":    sign(hs256, key, jwt.MapClaims{"aud": nil}),
		"no subject":     sign(hs256, key, jwt.MapClaims{"sub": ""}),
	}
	for name, token := range refused {
		t.Run(name, func(t *testing.T) {
			if subject, err := tokens.Verify(token); err == nil {
				t.Fatalf("accepted as %q", subject)
			}
		})
	}
}

func TestTokenIsValidOnlyForItsAudience(t *testing.T) {
	secret := rand.Text() + rand.Text()
	audiences := []auth.Audience{auth.Customer, auth.Driver, auth.Restaurant, auth.Service}
	for i, issued := range audiences {
		token, err := newTokens(t, secret, issued).Issue("alice", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		for j, wanted := range audiences {
			subject, err := newTokens(t, secret, wanted).Verify(token)
			if valid := err == nil; valid != (i == j) {
				t.Errorf("token for %q used as %q: got %q, %v", issued, wanted, subject, err)
			}
		}
	}
}

func TestShortSecretIsRefused(t *testing.T) {
	if _, err := auth.NewTokens("short", auth.Customer, time.Now); err == nil {
		t.Fatal("accepted")
	}
}
