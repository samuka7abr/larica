-- name: SaveOrder :exec
INSERT INTO orders (order_id, customer_id, next_attempt_at)
VALUES (@order_id, NULLIF(@customer_id::text, ''), @now)
ON CONFLICT (order_id) DO UPDATE SET customer_id = COALESCE(orders.customer_id, EXCLUDED.customer_id);

-- name: InsertNotification :execrows
INSERT INTO notifications (order_id, kind, message, step, state, occurred_at, created_at, traceparent, tracestate)
VALUES (@order_id, @kind, @message, @step, 'pending', @occurred_at, @now, @traceparent, @tracestate)
ON CONFLICT (order_id, kind) DO NOTHING;
