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

-- name: DeletePublished :execrows
-- Rows another instance is deleting are left to it. The relay only updates rows
-- that are still pending, so the two never wait for each other.
DELETE FROM outbox
WHERE id = ANY(ARRAY(
    SELECT expired.id FROM outbox AS expired
    WHERE expired.published_at < @before::timestamptz
    ORDER BY expired.published_at
    LIMIT @batch::int
    FOR UPDATE SKIP LOCKED
));
