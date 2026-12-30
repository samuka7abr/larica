// Package httpapi exposes the Order service to customers.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order/app"
	"github.com/samuka7abr/larica/internal/order/domain"
)

const (
	maxBodyBytes = 64 << 10
	maxKeyLength = 255
	// Seconds to wait when the menu cannot be read.
	retryAfter = "5"
)

// Verifier returns the customer ID of a valid token.
type Verifier interface {
	Verify(token string) (string, error)
}

// New returns the routes of the service.
func New(service *app.Service, tokens Verifier, options ...Option) http.Handler {
	api := &api{service: service, tokens: tokens}
	for _, option := range options {
		option(api)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /orders", api.authenticated(api.limited(api.create)))
	mux.HandleFunc("GET /orders/{id}", api.authenticated(api.get))
	mux.HandleFunc("POST /orders/{id}/cancel", api.authenticated(api.cancel))
	return mux
}

type api struct {
	service *app.Service
	tokens  Verifier
	limiter *limiter // nil for no limit
}

type handler func(w http.ResponseWriter, r *http.Request, customerID string)

func (a *api) authenticated(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		customerID, err := a.tokens.Verify(token)
		if err != nil || !strings.EqualFold(scheme, "Bearer") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized", "a valid bearer token is required")
			return
		}
		next(w, r, customerID)
	}
}

// createRequest ignores unknown fields, including any price sent by the client.
type createRequest struct {
	RestaurantID string `json:"restaurant_id"`
	Items        []struct {
		MenuItemID string `json:"menu_item_id"`
		Quantity   int    `json:"quantity"`
	} `json:"items"`
	Dropoff struct {
		Address   string   `json:"address"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	} `json:"dropoff"`
}

func (a *api) create(w http.ResponseWriter, r *http.Request, customerID string) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > maxKeyLength || !utf8.ValidString(key) {
		writeError(w, http.StatusBadRequest, "invalid_idempotency_key", "the Idempotency-Key header must have from 1 to 255 bytes of UTF-8")
		return
	}
	var body createRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "the body must be a JSON object of at most 64 KiB")
		return
	}
	if body.Dropoff.Latitude == nil || body.Dropoff.Longitude == nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_order", "dropoff needs latitude and longitude")
		return
	}
	command := app.CreateOrder{
		RestaurantID: body.RestaurantID,
		Dropoff: domain.Address{
			Text:     body.Dropoff.Address,
			Location: domain.Location{Latitude: *body.Dropoff.Latitude, Longitude: *body.Dropoff.Longitude},
		},
	}
	for _, item := range body.Items {
		command.Items = append(command.Items, app.ItemChoice(item))
	}

	created, err := a.service.Create(r.Context(), customerID, key, command)
	if err != nil {
		fail(r.Context(), w, err)
		return
	}
	w.Header().Set("Location", "/orders/"+created.ID.String())
	writeJSON(w, http.StatusAccepted, newResponse(created))
}

func (a *api) get(w http.ResponseWriter, r *http.Request, customerID string) {
	a.withOrder(w, r, customerID, a.service.Get)
}

func (a *api) cancel(w http.ResponseWriter, r *http.Request, customerID string) {
	a.withOrder(w, r, customerID, a.service.Cancel)
}

func (a *api) withOrder(w http.ResponseWriter, r *http.Request, customerID string,
	action func(context.Context, string, uuid.UUID) (*domain.Order, error),
) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		fail(r.Context(), w, domain.ErrNotFound)
		return
	}
	o, err := action(r.Context(), customerID, id)
	if err != nil {
		fail(r.Context(), w, err)
		return
	}
	writeJSON(w, http.StatusOK, newResponse(o))
}

type itemResponse struct {
	MenuItemID     string `json:"menu_item_id"`
	Name           string `json:"name"`
	Quantity       int    `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

type orderResponse struct {
	ID           uuid.UUID      `json:"id"`
	RestaurantID string         `json:"restaurant_id"`
	Status       string         `json:"status"`
	CancelReason string         `json:"cancel_reason,omitempty"`
	Items        []itemResponse `json:"items"`
	TotalCents   int64          `json:"total_cents"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

func newResponse(o *domain.Order) orderResponse {
	items := make([]itemResponse, len(o.Items))
	for i, item := range o.Items {
		items[i] = itemResponse(item)
	}
	return orderResponse{
		ID:           o.ID,
		RestaurantID: o.RestaurantID,
		Status:       string(o.Status),
		CancelReason: string(o.CancelReason),
		Items:        items,
		TotalCents:   o.TotalCents,
		CreatedAt:    o.CreatedAt,
		UpdatedAt:    o.UpdatedAt,
	}
}

func fail(ctx context.Context, w http.ResponseWriter, err error) {
	var invalid *domain.ValidationError
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "order not found")
	case errors.Is(err, domain.ErrNotCancellable):
		writeError(w, http.StatusConflict, "not_cancellable", err.Error())
	case errors.Is(err, app.ErrKeyReused):
		writeError(w, http.StatusConflict, "idempotency_key_reused", err.Error())
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, "invalid_order", invalid.Error())
	case errors.Is(err, domain.ErrUnknownRestaurant),
		errors.Is(err, domain.ErrUnknownItem),
		errors.Is(err, domain.ErrItemUnavailable):
		writeError(w, http.StatusUnprocessableEntity, "not_on_the_menu", err.Error())
	case errors.Is(err, domain.ErrMenuUnavailable):
		slog.WarnContext(ctx, "menu cannot be read", "error", err)
		w.Header().Set("Retry-After", retryAfter)
		writeError(w, http.StatusServiceUnavailable, "menu_unavailable", "the menu cannot be read now, try again")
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
