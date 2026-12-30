-- +goose Up
CREATE TABLE restaurants (
    id        text PRIMARY KEY CHECK (id ~ '^[a-z0-9-]{1,64}$'),
    name      text             NOT NULL,
    latitude  double precision NOT NULL,
    longitude double precision NOT NULL
);

CREATE TABLE menu_items (
    restaurant_id text    NOT NULL REFERENCES restaurants (id),
    id            text    NOT NULL CHECK (id ~ '^[a-z0-9-]{1,64}$'),
    name          text    NOT NULL,
    price_cents   bigint  NOT NULL CHECK (price_cents BETWEEN 1 AND 10000000),
    available     boolean NOT NULL,
    PRIMARY KEY (restaurant_id, id)
);

-- +goose Down
DROP TABLE menu_items;
DROP TABLE restaurants;
