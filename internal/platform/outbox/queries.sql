-- name: InsertMessage :exec
INSERT INTO outbox (event_id, topic, key, payload)
VALUES ($1, $2, $3, $4);
