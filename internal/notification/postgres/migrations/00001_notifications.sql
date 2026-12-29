-- +goose Up
CREATE TABLE orders (
    order_id        uuid PRIMARY KEY,
    -- NULL until order.status_changed tells it. Nothing is sent before.
    customer_id     text,
    -- When the sender may look at the order again.
    next_attempt_at timestamptz NOT NULL
);

CREATE TABLE notifications (
    order_id    uuid        NOT NULL REFERENCES orders,
    -- With the order, what keeps a notice from being repeated.
    kind        text        NOT NULL,
    message     text        NOT NULL,
    -- Place in the life of the order, to skip a notice that was overtaken.
    step        integer     NOT NULL,
    state       text        NOT NULL CHECK (state IN ('pending', 'sent', 'skipped')),
    occurred_at timestamptz NOT NULL,
    created_at  timestamptz NOT NULL,
    sent_at     timestamptz,
    traceparent text        NOT NULL,
    tracestate  text        NOT NULL,
    PRIMARY KEY (order_id, kind)
);

-- What the sender picks up next.
CREATE INDEX notifications_pending ON notifications (order_id) WHERE state = 'pending';

-- +goose Down
DROP TABLE notifications;
DROP TABLE orders;
