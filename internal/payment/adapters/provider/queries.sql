-- name: InsertOperation :one
-- A concurrent call with the same key gets what the first one did: the update
-- changes nothing, and is there to return that row.
INSERT INTO simulated_provider_operations (idempotency_key, reference, amount_cents, approved, decline_reason)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (idempotency_key) DO UPDATE SET idempotency_key = EXCLUDED.idempotency_key
RETURNING *;

-- name: GetOperation :one
SELECT * FROM simulated_provider_operations WHERE idempotency_key = $1;
