package httpapi

import (
	"net/http"

	"github.com/samuka7abr/larica/internal/restaurant"
)

type restaurantResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type itemResponse struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PriceCents int64  `json:"price_cents"`
	Available  bool   `json:"available"`
}

type menuResponse struct {
	restaurantResponse
	Items []itemResponse `json:"items"`
}

func newRestaurantResponse(r restaurant.Restaurant) restaurantResponse {
	return restaurantResponse{ID: r.ID, Name: r.Name, Latitude: r.Location.Latitude, Longitude: r.Location.Longitude}
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	all, err := a.menu.Restaurants(r.Context())
	if err != nil {
		fail(r.Context(), w, err)
		return
	}
	restaurants := make([]restaurantResponse, len(all))
	for i, found := range all {
		restaurants[i] = newRestaurantResponse(found)
	}
	writeJSON(w, http.StatusOK, map[string]any{"restaurants": restaurants})
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	menu, err := a.menu.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(r.Context(), w, err)
		return
	}
	items := make([]itemResponse, len(menu.Items))
	for i, item := range menu.Items {
		items[i] = itemResponse(item)
	}
	writeJSON(w, http.StatusOK, menuResponse{restaurantResponse: newRestaurantResponse(menu.Restaurant), Items: items})
}

func (a *api) saveRestaurant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string   `json:"name"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	}
	if !decode(w, r, &body) {
		return
	}
	// Zero is a valid coordinate, so a missing one cannot default to it.
	if body.Latitude == nil || body.Longitude == nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_menu", "latitude and longitude are required")
		return
	}
	saved := restaurant.Restaurant{
		ID: r.PathValue("id"), Name: body.Name,
		Location: restaurant.Location{Latitude: *body.Latitude, Longitude: *body.Longitude},
	}
	if err := a.menu.SaveRestaurant(r.Context(), saved); err != nil {
		fail(r.Context(), w, err)
		return
	}
	writeJSON(w, http.StatusOK, newRestaurantResponse(saved))
}

func (a *api) saveItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string `json:"name"`
		PriceCents int64  `json:"price_cents"`
		Available  *bool  `json:"available"`
	}
	if !decode(w, r, &body) {
		return
	}
	// A forgotten field must not take the item off the menu.
	if body.Available == nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_menu", "available is required")
		return
	}
	item := restaurant.Item{ID: r.PathValue("item_id"), Name: body.Name, PriceCents: body.PriceCents, Available: *body.Available}
	if err := a.menu.SaveItem(r.Context(), r.PathValue("id"), item); err != nil {
		fail(r.Context(), w, err)
		return
	}
	writeJSON(w, http.StatusOK, itemResponse(item))
}
