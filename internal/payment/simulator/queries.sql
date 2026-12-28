-- name: InsertOperation :execrows
INSERT INTO simulated_provider_operations (idempotency_key, reference, amount_cents, approved, decline_reason)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING;

-- name: GetOperation :one
SELECT * FROM simulated_provider_operations WHERE idempotency_key = $1;
