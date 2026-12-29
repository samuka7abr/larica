-- name: InsertApproval :execrows
INSERT INTO approvals (order_id, restaurant_id, items, expires_at, state, reason, traceparent, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (order_id) DO NOTHING;

-- A rejected order keeps its answer: the refund that follows is caused by it.
-- name: CancelApproval :execrows
UPDATE approvals SET state = 'cancelled', updated_at = sqlc.arg(now)
WHERE order_id = sqlc.arg(order_id) AND state IN ('pending', 'accepted');

-- name: LockApproval :one
SELECT * FROM approvals WHERE order_id = $1 FOR UPDATE;

-- name: SaveAnswer :exec
UPDATE approvals SET state = $2, reason = $3, updated_at = $4 WHERE order_id = $1;

-- name: ListPendingApprovals :many
SELECT * FROM approvals
WHERE restaurant_id = sqlc.arg(restaurant_id) AND state = 'pending' AND expires_at > sqlc.arg(now)
ORDER BY created_at, order_id;

-- The oldest order still open that no other instance is answering.
-- name: LockNextPendingApproval :one
SELECT * FROM approvals
WHERE state = 'pending' AND expires_at > sqlc.arg(now) AND created_at <= sqlc.arg(created_before)
ORDER BY created_at
LIMIT 1
FOR UPDATE SKIP LOCKED;
