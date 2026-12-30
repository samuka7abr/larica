-- +goose Up
-- An order waiting for the answer of its restaurant, or already answered. There
-- is no foreign key: an order for an unknown restaurant is rejected, not lost.
-- "expired" is not a state, it is a pending row whose expires_at has passed.
CREATE TABLE approvals (
    order_id      uuid PRIMARY KEY,
    restaurant_id text        NOT NULL,
    -- The snapshot sent by Order: menu_item_id, name, quantity, unit_price_cents.
    items         jsonb       NOT NULL,
    expires_at    timestamptz NOT NULL,
    state         text        NOT NULL CHECK (state IN ('pending', 'accepted', 'rejected', 'cancelled')),
    -- Empty unless rejected.
    reason        text        NOT NULL DEFAULT '' CHECK (reason IN ('', 'closed', 'item_unavailable', 'too_busy')),
    traceparent   text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL,
    updated_at    timestamptz NOT NULL
);

-- What a restaurant has to answer.
CREATE INDEX approvals_by_restaurant ON approvals (restaurant_id, created_at) WHERE state = 'pending';
-- What the automatic answer picks up next.
CREATE INDEX approvals_pending ON approvals (created_at) WHERE state = 'pending';

-- +goose Down
DROP TABLE approvals;
