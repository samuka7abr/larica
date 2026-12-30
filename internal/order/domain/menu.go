package domain

import "errors"

// Reasons for not finding what was ordered on a menu.
var (
	ErrUnknownRestaurant = errors.New("unknown restaurant")
	ErrUnknownItem       = errors.New("unknown menu item")
	ErrItemUnavailable   = errors.New("menu item is unavailable")
	// ErrMenuUnavailable means that the menu cannot be read now.
	ErrMenuUnavailable = errors.New("menu cannot be read")
)

// MenuItem is an entry of a menu.
type MenuItem struct {
	Name       string
	PriceCents int64
	Available  bool
}

// Restaurant has where it is and the items of its menu by ID.
type Restaurant struct {
	Location Location
	Items    map[string]MenuItem
}
