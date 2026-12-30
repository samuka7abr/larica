package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/restaurant"
)

// The restaurant sees what to prepare and until when, nothing of the customer.
type orderResponse struct {
	OrderID    string      `json:"order_id"`
	Items      []orderItem `json:"items"`
	TotalCents int64       `json:"total_cents"`
	ExpiresAt  time.Time   `json:"expires_at"`
}

type orderItem struct {
	MenuItemID     string `json:"menu_item_id"`
	Name           string `json:"name"`
	Quantity       uint32 `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

type answerResponse struct {
	OrderID string `json:"order_id"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
}

func (a *api) orderRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /restaurants/{id}/orders", a.owner(a.listOrders))
	mux.HandleFunc("POST /restaurants/{id}/orders/{order_id}/accept", a.owner(a.accept))
	mux.HandleFunc("POST /restaurants/{id}/orders/{order_id}/reject", a.owner(a.reject))
}

// listOrders only lists what still waits for an answer.
func (a *api) listOrders(w http.ResponseWriter, r *http.Request) {
	if status := r.URL.Query().Get("status"); status != "" && status != string(restaurant.Pending) {
		writeError(w, http.StatusUnprocessableEntity, "invalid_status", `status must be "pending"`)
		return
	}
	pending, err := a.approvals.Pending(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(r.Context(), w, err)
		return
	}
	orders := make([]orderResponse, len(pending))
	for i, approval := range pending {
		items := make([]orderItem, len(approval.Items))
		for j, item := range approval.Items {
			items[j] = orderItem(item)
		}
		orders[i] = orderResponse{
			OrderID:    approval.OrderID.String(),
			Items:      items,
			TotalCents: approval.TotalCents(),
			ExpiresAt:  approval.ExpiresAt.UTC(),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": orders})
}

func (a *api) accept(w http.ResponseWriter, r *http.Request) {
	a.answer(w, r, a.approvals.Accept)
}

func (a *api) reject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason restaurant.Reason `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !body.Reason.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid_answer", "reason must be closed, item_unavailable or too_busy")
		return
	}
	a.answer(w, r, func(ctx context.Context, restaurantID string, orderID uuid.UUID) (restaurant.Approval, error) {
		return a.approvals.Reject(ctx, restaurantID, orderID, body.Reason)
	})
}

type answerFunc func(ctx context.Context, restaurantID string, orderID uuid.UUID) (restaurant.Approval, error)

func (a *api) answer(w http.ResponseWriter, r *http.Request, give answerFunc) {
	orderID, err := uuid.Parse(r.PathValue("order_id"))
	if err != nil {
		fail(r.Context(), w, restaurant.ErrOrderNotFound)
		return
	}
	approval, err := give(r.Context(), r.PathValue("id"), orderID)
	if err != nil {
		fail(r.Context(), w, err)
		return
	}
	writeJSON(w, http.StatusOK, answerResponse{
		OrderID: orderID.String(), Status: string(approval.State), Reason: string(approval.Reason),
	})
}
