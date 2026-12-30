-- +goose Up
ALTER TABLE orders ADD COLUMN deadline_at timestamptz;

-- Orders created before deadlines existed would wait forever.
UPDATE orders SET deadline_at = now() WHERE status IN ('pending_payment', 'awaiting_restaurant');

CREATE INDEX orders_deadline ON orders (deadline_at) WHERE deadline_at IS NOT NULL;

-- +goose Down
ALTER TABLE orders DROP COLUMN deadline_at;
