-- +goose Up
-- The pending notices, the oldest first, so that claiming one order does not
-- read all the others that are waiting.
CREATE INDEX notifications_due ON notifications (created_at) WHERE state = 'pending';
DROP INDEX notifications_pending;

-- +goose Down
CREATE INDEX notifications_pending ON notifications (order_id) WHERE state = 'pending';
DROP INDEX notifications_due;
