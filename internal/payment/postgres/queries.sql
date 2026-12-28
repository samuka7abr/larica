-- name: InsertPayment :execrows
INSERT INTO payments (order_id, id, customer_id, amount_cents, status, decline_reason, provider_reference, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, @now, @now)
ON CONFLICT (order_id) DO NOTHING;

-- name: GetPaymentForUpdate :one
SELECT * FROM payments WHERE order_id = $1 FOR UPDATE;

-- name: UpdatePayment :exec
UPDATE payments
SET status = $2, decline_reason = $3, provider_reference = $4, updated_at = @now
WHERE order_id = $1;
