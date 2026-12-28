-- +goose Up
CREATE TABLE orders (
    id                uuid PRIMARY KEY,
    customer_id       text             NOT NULL,
    restaurant_id     text             NOT NULL,
    status            text             NOT NULL CHECK (status IN (
        'pending_payment', 'awaiting_restaurant', 'preparing', 'driver_assigned',
        'picked_up', 'delivered', 'refunding', 'cancelled')),
    cancel_reason     text             NOT NULL,
    payment_id        text             NOT NULL,
    total_cents       bigint           NOT NULL CHECK (total_cents > 0),
    pickup_latitude   double precision NOT NULL,
    pickup_longitude  double precision NOT NULL,
    dropoff_address   text             NOT NULL,
    dropoff_latitude  double precision NOT NULL,
    dropoff_longitude double precision NOT NULL,
    idempotency_key   text             NOT NULL,
    request_hash      bytea            NOT NULL,
    created_at        timestamptz      NOT NULL,
    updated_at        timestamptz      NOT NULL,
    UNIQUE (customer_id, idempotency_key)
);

CREATE TABLE order_items (
    order_id         uuid    NOT NULL REFERENCES orders (id),
    position         integer NOT NULL,
    menu_item_id     text    NOT NULL,
    name             text    NOT NULL,
    quantity         integer NOT NULL CHECK (quantity > 0),
    unit_price_cents bigint  NOT NULL CHECK (unit_price_cents > 0),
    PRIMARY KEY (order_id, position)
);

-- +goose Down
DROP TABLE order_items;
DROP TABLE orders;
