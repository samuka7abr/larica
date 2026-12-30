-- +goose Up
CREATE TABLE deliveries (
    id                uuid PRIMARY KEY,
    -- Limits an order to one delivery.
    order_id          uuid             NOT NULL UNIQUE,
    status            text             NOT NULL CHECK (status IN (
        'searching', 'assigned', 'picked_up', 'completed', 'failed', 'cancelled')),
    driver_id         text             NOT NULL,
    former_drivers    text[]           NOT NULL,
    pickup_latitude   double precision NOT NULL,
    pickup_longitude  double precision NOT NULL,
    dropoff_address   text             NOT NULL,
    dropoff_latitude  double precision NOT NULL,
    dropoff_longitude double precision NOT NULL,
    traceparent       text             NOT NULL,
    tracestate        text             NOT NULL,
    requested_at      timestamptz      NOT NULL,
    updated_at        timestamptz      NOT NULL,
    deadline_at       timestamptz,
    next_attempt_at   timestamptz,
    nearby_at         timestamptz
);

CREATE INDEX deliveries_next_attempt ON deliveries (next_attempt_at) WHERE next_attempt_at IS NOT NULL;
CREATE INDEX deliveries_pickup_deadline ON deliveries (deadline_at) WHERE status = 'assigned';

-- A driver is busy while there is a row here. The primary key is what limits
-- them to one delivery.
CREATE TABLE busy_drivers (
    driver_id   text PRIMARY KEY,
    delivery_id uuid NOT NULL UNIQUE REFERENCES deliveries (id)
);

-- +goose Down
DROP TABLE busy_drivers;
DROP TABLE deliveries;
