-- name: InsertMessage :execrows
INSERT INTO simulated_provider_messages (idempotency_key) VALUES ($1)
ON CONFLICT DO NOTHING;
