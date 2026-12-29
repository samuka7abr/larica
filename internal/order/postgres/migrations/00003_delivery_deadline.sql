-- +goose Up
-- Orders that were already waiting for a driver would wait forever. They get the
-- default DELIVERY_TIMEOUT, so the ones in flight are not refunded at once.
UPDATE orders SET deadline_at = now() + interval '10 minutes' WHERE status = 'preparing';

-- Keeps the age of the oldest order in each status cheap to measure.
CREATE INDEX orders_open ON orders (status, updated_at) WHERE status NOT IN ('delivered', 'cancelled');

-- +goose Down
DROP INDEX orders_open;
UPDATE orders SET deadline_at = NULL WHERE status = 'preparing';
