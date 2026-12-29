-- name: InsertDelivery :execrows
INSERT INTO deliveries (
    id, order_id, status, driver_id, former_drivers, pickup_latitude, pickup_longitude,
    dropoff_address, dropoff_latitude, dropoff_longitude, traceparent, tracestate,
    requested_at, updated_at, deadline_at, next_attempt_at
) VALUES ($1, $2, $3, '', '{}', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (order_id) DO NOTHING;

-- name: GetDeliveryForUpdate :one
SELECT * FROM deliveries WHERE id = $1 FOR UPDATE;

-- name: GetDeliveryByOrderForUpdate :one
SELECT * FROM deliveries WHERE order_id = $1 FOR UPDATE;

-- name: ReserveSearch :one
UPDATE deliveries SET next_attempt_at = @next_attempt::timestamptz
WHERE id = (
    SELECT id FROM deliveries
    WHERE next_attempt_at <= @now::timestamptz
    ORDER BY next_attempt_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: NextLatePickup :one
SELECT * FROM deliveries
WHERE status = 'assigned' AND deadline_at <= @now::timestamptz
ORDER BY deadline_at
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: UpdateDelivery :exec
UPDATE deliveries
SET status = $2, driver_id = $3, former_drivers = $4, updated_at = $5,
    deadline_at = $6, next_attempt_at = $7, nearby_at = $8
WHERE id = $1;

-- name: OccupyDriver :execrows
INSERT INTO busy_drivers (driver_id, delivery_id) VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: ReleaseDriver :exec
DELETE FROM busy_drivers WHERE delivery_id = $1;

-- name: ListActive :many
SELECT deliveries.* FROM busy_drivers JOIN deliveries ON deliveries.id = busy_drivers.delivery_id;
