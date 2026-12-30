package domain_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order/domain"
)

var now = time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

func draft() domain.Draft {
	return domain.Draft{
		ID:           uuid.MustParse("01941000-0000-7000-8000-000000000001"),
		CustomerID:   "customer-1",
		RestaurantID: "restaurant-1",
		Pickup:       domain.Location{Latitude: -23.56, Longitude: -46.65},
		Dropoff: domain.Address{
			Text:     "Rua Augusta, 100",
			Location: domain.Location{Latitude: -23.55, Longitude: -46.66},
		},
		Items: []domain.Item{
			{MenuItemID: "burger", Name: "Burger", Quantity: 2, UnitPriceCents: 2590},
			{MenuItemID: "soda", Name: "Soda", Quantity: 1, UnitPriceCents: 700},
		},
	}
}

func TestNewOrder(t *testing.T) {
	o, events, err := domain.New(draft(), timeouts, now)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != domain.StatusPendingPayment || o.TotalCents != 5880 {
		t.Fatalf("got status %s and total %d", o.Status, o.TotalCents)
	}
	if !o.CreatedAt.Equal(now) || !o.UpdatedAt.Equal(now) {
		t.Fatalf("got timestamps %s and %s", o.CreatedAt, o.UpdatedAt)
	}
	want := []domain.Event{
		domain.StatusChanged{CustomerID: "customer-1", Current: domain.StatusPendingPayment},
		domain.PaymentRequested{CustomerID: "customer-1", AmountCents: 5880},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("got events %+v", events)
	}
}

func TestNewOrderValidation(t *testing.T) {
	tests := map[string]struct {
		change func(*domain.Draft)
		field  string
	}{
		"no restaurant":       {func(d *domain.Draft) { d.RestaurantID = "" }, "restaurant_id"},
		"no items":            {func(d *domain.Draft) { d.Items = nil }, "items"},
		"too many items":      {func(d *domain.Draft) { d.Items = make([]domain.Item, 51) }, "items"},
		"zero quantity":       {func(d *domain.Draft) { d.Items[1].Quantity = 0 }, "items[1].quantity"},
		"negative quantity":   {func(d *domain.Draft) { d.Items[0].Quantity = -1 }, "items[0].quantity"},
		"huge quantity":       {func(d *domain.Draft) { d.Items[0].Quantity = 100 }, "items[0].quantity"},
		"free item":           {func(d *domain.Draft) { d.Items[0].UnitPriceCents = 0 }, "items[0].unit_price"},
		"blank address":       {func(d *domain.Draft) { d.Dropoff.Text = "  " }, "dropoff.address"},
		"long address":        {func(d *domain.Draft) { d.Dropoff.Text = strings.Repeat("a", 501) }, "dropoff.address"},
		"latitude off range":  {func(d *domain.Draft) { d.Dropoff.Location.Latitude = 91 }, "dropoff.latitude"},
		"longitude off range": {func(d *domain.Draft) { d.Dropoff.Location.Longitude = -181 }, "dropoff.longitude"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d := draft()
			tt.change(&d)
			_, _, err := domain.New(d, timeouts, now)
			var invalid *domain.ValidationError
			if !errors.As(err, &invalid) || invalid.Field != tt.field {
				t.Fatalf("got %v, want an error in %s", err, tt.field)
			}
		})
	}
}

func TestCancelByCustomerBeforePayment(t *testing.T) {
	o, _, _ := domain.New(draft(), timeouts, now)
	later := now.Add(time.Minute)

	events, err := o.CancelByCustomer(later)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != domain.StatusCancelled || o.CancelReason != domain.ReasonCustomerRequest {
		t.Fatalf("got %s, %s", o.Status, o.CancelReason)
	}
	if !o.UpdatedAt.Equal(later) {
		t.Fatalf("got UpdatedAt %s", o.UpdatedAt)
	}
	want := []domain.Event{domain.StatusChanged{
		CustomerID: "customer-1",
		Previous:   domain.StatusPendingPayment,
		Current:    domain.StatusCancelled,
		Reason:     domain.ReasonCustomerRequest,
	}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("got events %+v", events)
	}
}

func TestCancelByCustomerAfterPaymentAsksForRefund(t *testing.T) {
	o, _, _ := domain.New(draft(), timeouts, now)
	o.Status, o.PaymentID = domain.StatusAwaitingRestaurant, "payment-1"

	events, err := o.CancelByCustomer(now)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Event{
		domain.StatusChanged{
			CustomerID: "customer-1",
			Previous:   domain.StatusAwaitingRestaurant,
			Current:    domain.StatusRefunding,
			Reason:     domain.ReasonCustomerRequest,
		},
		domain.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: domain.ReasonCustomerRequest},
	}
	if o.Status != domain.StatusRefunding || !reflect.DeepEqual(events, want) {
		t.Fatalf("got %s and events %+v", o.Status, events)
	}
}

func TestRefusedCancellationChangesNothing(t *testing.T) {
	o, _, _ := domain.New(draft(), timeouts, now)
	o.Status = domain.StatusPreparing
	before := *o

	events, err := o.CancelByCustomer(now.Add(time.Minute))
	if !errors.Is(err, domain.ErrNotCancellable) || events != nil {
		t.Fatalf("got %v and events %+v", err, events)
	}
	if !reflect.DeepEqual(*o, before) {
		t.Fatalf("order changed to %+v", *o)
	}
}
