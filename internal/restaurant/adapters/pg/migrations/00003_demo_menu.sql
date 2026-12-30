-- +goose Up
-- The same menu Order has in memory, so "make up" keeps working.
INSERT INTO restaurants (id, name, latitude, longitude) VALUES
    ('burger-house', 'Burger House', -23.5614, -46.6559),
    ('pizza-place', 'Pizza Place', -23.5505, -46.6333);

INSERT INTO menu_items (restaurant_id, id, name, price_cents, available) VALUES
    ('burger-house', 'classic-burger', 'Classic burger', 2590, true),
    ('burger-house', 'fries', 'French fries', 1290, true),
    ('burger-house', 'soda', 'Soda', 700, true),
    ('burger-house', 'milkshake', 'Milkshake', 1890, false),
    ('pizza-place', 'margherita', 'Margherita pizza', 4990, true),
    ('pizza-place', 'soda', 'Soda', 800, true);

-- +goose Down
-- Nothing: the restaurants may have changed their menus since.
