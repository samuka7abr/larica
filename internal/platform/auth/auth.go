// Package auth issues and verifies the test tokens. There is no login screen:
// a token comes from "make token".
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	issuer          = "larica-dev"
	minSecretLength = 32
)

// Audience is who a token is for. The same ID may exist in more than one.
type Audience string

const (
	Customer Audience = "larica" // from before there were drivers
	Driver   Audience = "larica-driver"
	// Restaurant has the restaurant ID as the subject.
	Restaurant Audience = "larica-restaurant"
	// Service is for the calls between services.
	Service Audience = "larica-service"
)

// Tokens signs and verifies the JWTs of one audience with a shared secret.
type Tokens struct {
	secret   []byte
	audience Audience
	now      func() time.Time
}

// NewTokens refuses secrets that are too short for HS256.
func NewTokens(secret string, audience Audience, now func() time.Time) (*Tokens, error) {
	if len(secret) < minSecretLength {
		return nil, fmt.Errorf("JWT secret must have at least %d bytes", minSecretLength)
	}
	return &Tokens{secret: []byte(secret), audience: audience, now: now}, nil
}

// Issue returns a token for the subject.
func (t *Tokens) Issue(subject string, ttl time.Duration) (string, error) {
	if subject == "" {
		return "", errors.New("token needs a subject")
	}
	now := t.now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer:    issuer,
		Audience:  jwt.ClaimStrings{string(t.audience)},
		Subject:   subject,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
	}).SignedString(t.secret)
}

// Session is who a valid token stands for, and until when.
type Session struct {
	Subject   string
	ExpiresAt time.Time
}

// Verify returns the subject of a valid token. A token for another audience, or
// for none, is refused.
func (t *Tokens) Verify(token string) (string, error) {
	session, err := t.Session(token)
	return session.Subject, err
}

// Session is Verify for whoever outlives a request, and has to stop when the
// token expires.
func (t *Tokens) Session(token string) (Session, error) {
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(token, &claims,
		func(*jwt.Token) (any, error) { return t.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(string(t.audience)),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(t.now),
	)
	if err != nil {
		return Session{}, fmt.Errorf("verify token: %w", err)
	}
	if claims.Subject == "" {
		return Session{}, errors.New("verify token: no subject")
	}
	return Session{Subject: claims.Subject, ExpiresAt: claims.ExpiresAt.Time}, nil
}
