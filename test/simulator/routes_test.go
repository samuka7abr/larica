// Package simulator_test checks the simulator against the other services,
// which its own packages may not import.
package simulator_test

import (
	"testing"

	"github.com/samuka7abr/larica/internal/order/adapters/memory"
	"github.com/samuka7abr/larica/internal/simulator/domain"
)

// The routes are recorded once, and snap to the streets.
const snap = 300 // meters

func TestRoutesCoverEveryRestaurantOfTheCatalog(t *testing.T) {
	file, err := domain.Load()
	if err != nil {
		t.Fatal(err)
	}
	places := map[string]domain.Point{}
	for _, place := range append(file.Restaurants, file.Customers...) {
		places[place.ID] = place.Point
	}
	recorded := map[[2]string]bool{}
	for _, route := range file.Routes {
		first, last := route.Points[0], route.Points[len(route.Points)-1]
		if domain.Distance(first, places[route.From]) > snap || domain.Distance(last, places[route.To]) > snap {
			t.Errorf("the route from %s to %s does not end at them", route.From, route.To)
		}
		recorded[[2]string{route.From, route.To}] = true
	}

	for id, restaurant := range memory.Default() {
		point, ok := places[id]
		want := domain.Point{Latitude: restaurant.Location.Latitude, Longitude: restaurant.Location.Longitude}
		if !ok || point != want {
			t.Errorf("%s is at %v in the catalog and at %v in the routes: run make routes", id, want, point)
		}
		for _, customer := range file.Customers {
			if !recorded[[2]string{id, customer.ID}] || !recorded[[2]string{customer.ID, id}] {
				t.Errorf("no routes both ways between %s and %s", id, customer.ID)
			}
		}
	}
}
