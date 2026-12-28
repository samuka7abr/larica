package order

import "errors"

// Errors shared by the use cases and the adapters.
var (
	ErrNotFound = errors.New("order not found")
	// ErrDuplicateKey means that the customer already used the idempotency key.
	ErrDuplicateKey = errors.New("idempotency key already used")
)
