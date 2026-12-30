-- +goose Up
CREATE TABLE payments (
    -- The primary key is what limits an order to one charge.
    order_id           uuid PRIMARY KEY,
    id                 uuid        NOT NULL UNIQUE,
    customer_id        text        NOT NULL,
    amount_cents       bigint      NOT NULL CHECK (amount_cents > 0),
    status             text        NOT NULL CHECK (status IN ('pending', 'approved', 'declined', 'refunded')),
    decline_reason     text        NOT NULL,
    provider_reference text        NOT NULL,
    created_at         timestamptz NOT NULL,
    updated_at         timestamptz NOT NULL
);

-- +goose Down
DROP TABLE payments;
