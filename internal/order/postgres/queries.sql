-- name: InsertOrder :execrows
INSERT INTO orders (
    id, customer_id, restaurant_id, status, cancel_reason, payment_id, total_cents,
    pickup_latitude, pickup_longitude, dropoff_address, dropoff_latitude, dropoff_longitude,
    idempotency_key, request_hash, created_at, updated_at, deadline_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
ON CONFLICT (customer_id, idempotency_key) DO NOTHING;

-- name: InsertItems :copyfrom
INSERT INTO order_items (order_id, position, menu_item_id, name, quantity, unit_price_cents)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetOrder :one
SELECT * FROM orders WHERE id = $1;

-- name: GetOrderForUpdate :one
SELECT * FROM orders WHERE id = $1 FOR UPDATE;

-- name: GetOrderByKey :one
SELECT * FROM orders WHERE customer_id = $1 AND idempotency_key = $2;

-- name: ListItems :many
SELECT * FROM order_items WHERE order_id = $1 ORDER BY position;

-- name: UpdateOrder :exec
UPDATE orders
SET status = $2, cancel_reason = $3, payment_id = $4, updated_at = $5, deadline_at = $6
WHERE id = $1;

-- name: NextExpired :one
SELECT id FROM orders
WHERE deadline_at <= @now::timestamptz
ORDER BY deadline_at
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: OldestOpenOrders :many
-- When the order stuck the longest entered each status that is not final.
SELECT status, min(updated_at)::timestamptz AS since FROM orders
WHERE status NOT IN ('delivered', 'cancelled')
GROUP BY status;
