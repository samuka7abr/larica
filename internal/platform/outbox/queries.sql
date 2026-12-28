-- name: InsertMessage :exec
INSERT INTO outbox (event_id, topic, key, payload)
VALUES ($1, $2, $3, $4);

-- name: PendingMessages :many
SELECT id, event_id, topic, key, payload
FROM outbox
WHERE published_at IS NULL
ORDER BY id
LIMIT $1;

-- name: MarkPublished :exec
UPDATE outbox SET published_at = now() WHERE id = ANY(@ids::bigint[]);
