-- name: SaveOrder :exec
-- A known owner is never replaced, nor written again.
INSERT INTO orders (order_id, customer_id, next_attempt_at)
VALUES (@order_id, NULLIF(@customer_id::text, ''), @now)
ON CONFLICT (order_id) DO UPDATE SET customer_id = EXCLUDED.customer_id WHERE orders.customer_id IS NULL;

-- name: InsertNotification :execrows
-- SaveOrder and the notice in one trip to the database. The reference to the
-- order is checked when the statement ends, with both rows there.
WITH saved AS (
    INSERT INTO orders (order_id, customer_id, next_attempt_at)
    VALUES (@order_id, NULLIF(@customer_id::text, ''), @now)
    ON CONFLICT (order_id) DO UPDATE SET customer_id = EXCLUDED.customer_id WHERE orders.customer_id IS NULL
)
INSERT INTO notifications (order_id, kind, message, step, state, occurred_at, created_at, traceparent, tracestate)
VALUES (@order_id, @kind, @message, @step, 'pending', @occurred_at, @now, @traceparent, @tracestate)
ON CONFLICT (order_id, kind) DO NOTHING;

-- name: ClaimOrder :many
-- Reserves the order of the oldest pending notice that can be sent now, and
-- returns all its notices in the sequence of its life. It walks the pending
-- notices in the order of their index and stops at the first one, so a backlog
-- does not make each claim slower.
WITH claimed AS (
    UPDATE orders SET next_attempt_at = @lease_until
    WHERE order_id = (
        SELECT o.order_id FROM notifications n
        JOIN orders o ON o.order_id = n.order_id
        WHERE n.state = 'pending' AND o.customer_id IS NOT NULL AND o.next_attempt_at <= @now
        ORDER BY n.created_at
        FOR UPDATE OF o SKIP LOCKED
        LIMIT 1
    )
    RETURNING order_id, customer_id, attempts, next_attempt_at
)
SELECT c.order_id, c.customer_id::text AS customer_id, c.attempts, c.next_attempt_at,
       n.kind, n.message, n.step, n.state, n.traceparent, n.tracestate
FROM claimed c
JOIN notifications n ON n.order_id = c.order_id
ORDER BY n.step;

-- name: ReleaseOrder :exec
-- Only if the lease is still ours.
UPDATE orders SET next_attempt_at = @next_attempt_at, attempts = @attempts
WHERE order_id = @order_id AND next_attempt_at = @lease_until;

-- name: MarkNotification :exec
UPDATE notifications SET state = @state, sent_at = sqlc.narg(sent_at)
WHERE order_id = @order_id AND kind = @kind AND state = 'pending';
