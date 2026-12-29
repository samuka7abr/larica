-- name: InsertApproval :execrows
INSERT INTO approvals (order_id, restaurant_id, items, expires_at, state, reason, traceparent, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (order_id) DO NOTHING;

-- A rejected order keeps its answer: the refund that follows is caused by it.
-- name: CancelApproval :execrows
UPDATE approvals SET state = 'cancelled', updated_at = sqlc.arg(now)
WHERE order_id = sqlc.arg(order_id) AND state IN ('pending', 'accepted');
