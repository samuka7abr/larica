-- name: ListRestaurants :many
SELECT * FROM restaurants ORDER BY id;

-- name: GetRestaurant :one
SELECT * FROM restaurants WHERE id = $1;

-- name: ListItems :many
SELECT * FROM menu_items WHERE restaurant_id = $1 ORDER BY id;

-- name: UpsertRestaurant :exec
INSERT INTO restaurants (id, name, latitude, longitude) VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE SET name = excluded.name, latitude = excluded.latitude, longitude = excluded.longitude;

-- name: UpsertItem :exec
INSERT INTO menu_items (restaurant_id, id, name, price_cents, available) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (restaurant_id, id) DO UPDATE SET name = excluded.name, price_cents = excluded.price_cents, available = excluded.available;
