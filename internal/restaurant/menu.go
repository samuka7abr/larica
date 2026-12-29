package restaurant

// MaxPriceCents is R$ 100,000, far from overflowing the total of an order.
const MaxPriceCents = 10_000_000

// Item is an entry of the menu. It is never deleted, only made unavailable.
type Item struct {
	ID         string
	Name       string
	PriceCents int64
	Available  bool
}

// Validate returns a *ValidationError if a field cannot be saved.
func (i Item) Validate() error {
	switch {
	case !validID.MatchString(i.ID):
		return invalidID("menu_item_id")
	case i.PriceCents <= 0 || i.PriceCents > MaxPriceCents:
		return &ValidationError{Field: "price_cents", Problem: "must be from 1 to 10000000"}
	}
	return validateName(i.Name)
}

// Menu is a restaurant and its items, ordered by ID.
type Menu struct {
	Restaurant
	Items []Item
}
