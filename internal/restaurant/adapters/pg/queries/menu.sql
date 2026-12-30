-- name: ListRestaurants :many
SELECT * FROM restaurants ORDER BY id;

-- The restaurant in one round trip, with all its items or only those of ids. A
-- restaurant without any of them still comes as one row, with a null item.
-- name: ReadMenu :many
SELECT sqlc.embed(r), i.id AS item_id, i.name AS item_name, i.price_cents, i.available
FROM restaurants r
LEFT JOIN menu_items i ON i.restaurant_id = r.id
    AND (sqlc.arg(every)::boolean OR i.id = ANY(sqlc.arg(ids)::text[]))
WHERE r.id = sqlc.arg(restaurant_id)
ORDER BY i.id;

-- name: UpsertRestaurant :exec
INSERT INTO restaurants (id, name, latitude, longitude) VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE SET name = excluded.name, latitude = excluded.latitude, longitude = excluded.longitude;

-- name: UpsertItem :exec
INSERT INTO menu_items (restaurant_id, id, name, price_cents, available) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (restaurant_id, id) DO UPDATE SET name = excluded.name, price_cents = excluded.price_cents, available = excluded.available;
