-- +goose Up
-- Failed tries in a row, to wait longer after each one.
ALTER TABLE orders ADD COLUMN attempts integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE orders DROP COLUMN attempts;
