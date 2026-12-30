package domain

// The recorded routes connect each restaurant with each customer point, both
// ways. The restaurants repeat what is in the catalog of Order, which the
// simulator may not import; a test under test/ keeps them equal.
// The ends of the recorded routes.
var (
	Restaurants = []Place{
		{ID: "burger-house", Point: Point{-23.5614, -46.6559}},
		{ID: "pizza-place", Point: Point{-23.5505, -46.6333}},
	}
	Customers = []Place{
		{ID: "c01", Point: Point{-23.5558, -46.6620}},
		{ID: "c02", Point: Point{-23.5665, -46.6640}},
		{ID: "c03", Point: Point{-23.5702, -46.6512}},
		{ID: "c04", Point: Point{-23.5648, -46.6437}},
		{ID: "c05", Point: Point{-23.5537, -46.6521}},
		{ID: "c06", Point: Point{-23.5469, -46.6582}},
		{ID: "c07", Point: Point{-23.5432, -46.6445}},
		{ID: "c08", Point: Point{-23.5418, -46.6301}},
		{ID: "c09", Point: Point{-23.5489, -46.6237}},
		{ID: "c10", Point: Point{-23.5578, -46.6279}},
		{ID: "c11", Point: Point{-23.5601, -46.6381}},
		{ID: "c12", Point: Point{-23.5531, -46.6412}},
	}
)
