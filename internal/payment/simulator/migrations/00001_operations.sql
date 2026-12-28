-- +goose Up
-- The memory of the simulated provider, as if it were another company. The
-- Payment service never reads it.
CREATE TABLE simulated_provider_operations (
    idempotency_key text PRIMARY KEY,
    reference       text        NOT NULL,
    amount_cents    bigint      NOT NULL,
    approved        boolean     NOT NULL,
    decline_reason  text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE simulated_provider_operations;
