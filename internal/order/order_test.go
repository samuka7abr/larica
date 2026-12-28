package order_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/order"
)

var now = time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

func draft() order.Draft {
	return order.Draft{
		ID:           uuid.MustParse("01941000-0000-7000-8000-000000000001"),
		CustomerID:   "customer-1",
		RestaurantID: "restaurant-1",
		Pickup:       order.Location{Latitude: -23.56, Longitude: -46.65},
		Dropoff: order.Address{
			Text:     "Rua Augusta, 100",
			Location: order.Location{Latitude: -23.55, Longitude: -46.66},
		},
		Items: []order.Item{
			{MenuItemID: "burger", Name: "Burger", Quantity: 2, UnitPriceCents: 2590},
			{MenuItemID: "soda", Name: "Soda", Quantity: 1, UnitPriceCents: 700},
		},
	}
}

func TestNewOrder(t *testing.T) {
	o, events, err := order.New(draft(), timeouts, now)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != order.StatusPendingPayment || o.TotalCents != 5880 {
		t.Fatalf("got status %s and total %d", o.Status, o.TotalCents)
	}
	if !o.CreatedAt.Equal(now) || !o.UpdatedAt.Equal(now) {
		t.Fatalf("got timestamps %s and %s", o.CreatedAt, o.UpdatedAt)
	}
	want := []order.Event{
		order.StatusChanged{CustomerID: "customer-1", Current: order.StatusPendingPayment},
		order.PaymentRequested{CustomerID: "customer-1", AmountCents: 5880},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("got events %+v", events)
	}
}

func TestNewOrderValidation(t *testing.T) {
	tests := map[string]struct {
		change func(*order.Draft)
		field  string
	}{
		"no restaurant":       {func(d *order.Draft) { d.RestaurantID = "" }, "restaurant_id"},
		"no items":            {func(d *order.Draft) { d.Items = nil }, "items"},
		"too many items":      {func(d *order.Draft) { d.Items = make([]order.Item, 51) }, "items"},
		"zero quantity":       {func(d *order.Draft) { d.Items[1].Quantity = 0 }, "items[1].quantity"},
		"negative quantity":   {func(d *order.Draft) { d.Items[0].Quantity = -1 }, "items[0].quantity"},
		"huge quantity":       {func(d *order.Draft) { d.Items[0].Quantity = 100 }, "items[0].quantity"},
		"free item":           {func(d *order.Draft) { d.Items[0].UnitPriceCents = 0 }, "items[0].unit_price"},
		"blank address":       {func(d *order.Draft) { d.Dropoff.Text = "  " }, "dropoff.address"},
		"long address":        {func(d *order.Draft) { d.Dropoff.Text = strings.Repeat("a", 501) }, "dropoff.address"},
		"latitude off range":  {func(d *order.Draft) { d.Dropoff.Location.Latitude = 91 }, "dropoff.latitude"},
		"longitude off range": {func(d *order.Draft) { d.Dropoff.Location.Longitude = -181 }, "dropoff.longitude"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d := draft()
			tt.change(&d)
			_, _, err := order.New(d, timeouts, now)
			var invalid *order.ValidationError
			if !errors.As(err, &invalid) || invalid.Field != tt.field {
				t.Fatalf("got %v, want an error in %s", err, tt.field)
			}
		})
	}
}

func TestCancelByCustomerBeforePayment(t *testing.T) {
	o, _, _ := order.New(draft(), timeouts, now)
	later := now.Add(time.Minute)

	events, err := o.CancelByCustomer(later)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != order.StatusCancelled || o.CancelReason != order.ReasonCustomerRequest {
		t.Fatalf("got %s, %s", o.Status, o.CancelReason)
	}
	if !o.UpdatedAt.Equal(later) {
		t.Fatalf("got UpdatedAt %s", o.UpdatedAt)
	}
	want := []order.Event{order.StatusChanged{
		CustomerID: "customer-1",
		Previous:   order.StatusPendingPayment,
		Current:    order.StatusCancelled,
		Reason:     order.ReasonCustomerRequest,
	}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("got events %+v", events)
	}
}

func TestCancelByCustomerAfterPaymentAsksForRefund(t *testing.T) {
	o, _, _ := order.New(draft(), timeouts, now)
	o.Status, o.PaymentID = order.StatusAwaitingRestaurant, "payment-1"

	events, err := o.CancelByCustomer(now)
	if err != nil {
		t.Fatal(err)
	}
	want := []order.Event{
		order.StatusChanged{
			CustomerID: "customer-1",
			Previous:   order.StatusAwaitingRestaurant,
			Current:    order.StatusRefunding,
			Reason:     order.ReasonCustomerRequest,
		},
		order.RefundRequested{PaymentID: "payment-1", AmountCents: 5880, Reason: order.ReasonCustomerRequest},
	}
	if o.Status != order.StatusRefunding || !reflect.DeepEqual(events, want) {
		t.Fatalf("got %s and events %+v", o.Status, events)
	}
}

func TestRefusedCancellationChangesNothing(t *testing.T) {
	o, _, _ := order.New(draft(), timeouts, now)
	o.Status = order.StatusPreparing
	before := *o

	events, err := o.CancelByCustomer(now.Add(time.Minute))
	if !errors.Is(err, order.ErrNotCancellable) || events != nil {
		t.Fatalf("got %v and events %+v", err, events)
	}
	if !reflect.DeepEqual(*o, before) {
		t.Fatalf("order changed to %+v", *o)
	}
}
