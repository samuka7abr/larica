// Package httpapi exposes the Restaurant service: the menus to anyone, and the
// changes and the orders to the restaurant itself.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/samuka7abr/larica/internal/restaurant"
	"github.com/samuka7abr/larica/internal/restaurant/app"
)

const maxBodyBytes = 64 << 10

// Verifier returns the restaurant ID of a valid token.
type Verifier interface {
	Verify(token string) (string, error)
}

// New returns the routes of the service.
func New(menu *app.Menu, approvals *app.Approvals, tokens Verifier) http.Handler {
	api := &api{menu: menu, approvals: approvals, tokens: tokens}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /restaurants", api.list)
	mux.HandleFunc("GET /restaurants/{id}/menu", api.get)
	mux.HandleFunc("PUT /restaurants/{id}", api.owner(api.saveRestaurant))
	mux.HandleFunc("PUT /restaurants/{id}/items/{item_id}", api.owner(api.saveItem))
	api.orderRoutes(mux)
	return mux
}

type api struct {
	menu      *app.Menu
	approvals *app.Approvals
	tokens    Verifier
}

// owner only lets through the restaurant of the path. To any other restaurant it
// does not exist.
func (a *api) owner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		restaurantID, err := a.tokens.Verify(token)
		if err != nil || !strings.EqualFold(scheme, "Bearer") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized", "a valid bearer token is required")
			return
		}
		if restaurantID != r.PathValue("id") {
			fail(r.Context(), w, restaurant.ErrNotFound)
			return
		}
		next(w, r)
	}
}

// decode reads the body into v, and answers the request if it cannot.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "the body must be a JSON object of at most 64 KiB")
		return false
	}
	return true
}

// refusals are the errors that the caller is told about.
var refusals = []struct {
	err    error
	status int
	code   string
}{
	{restaurant.ErrNotFound, http.StatusNotFound, "not_found"},
	{restaurant.ErrOrderNotFound, http.StatusNotFound, "not_found"},
	{restaurant.ErrExpired, http.StatusConflict, "expired"},
	{restaurant.ErrAnswered, http.StatusConflict, "already_answered"},
	{restaurant.ErrCancelled, http.StatusConflict, "cancelled"},
	{restaurant.ErrCannotPrepare, http.StatusConflict, "item_unavailable"},
}

func fail(ctx context.Context, w http.ResponseWriter, err error) {
	for _, refusal := range refusals {
		if errors.Is(err, refusal.err) {
			writeError(w, refusal.status, refusal.code, refusal.err.Error())
			return
		}
	}
	var invalid *restaurant.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, "invalid_menu", invalid.Error())
	default:
		slog.ErrorContext(ctx, "request failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the client is gone, nothing to do
}
