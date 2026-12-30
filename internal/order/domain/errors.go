package domain

import "errors"

// Request identifies the request that created an order, so that repeating it
// does not create another one.
type Request struct {
	IdempotencyKey string
	Hash           []byte
}

// Errors shared by the use cases and the adapters.
var (
	ErrNotFound = errors.New("order not found")
	// ErrDuplicateKey means that the customer already used the idempotency key.
	ErrDuplicateKey = errors.New("idempotency key already used")
)
