-- +goose Up
-- The memory of the simulated provider, as if it were another company. The
-- Notification service never reads it.
CREATE TABLE simulated_provider_messages (
    idempotency_key text PRIMARY KEY,
    created_at      timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE simulated_provider_messages;
