package delivery_test

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery"
)

var (
	start    = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	timeouts = delivery.Timeouts{Search: 2 * time.Minute, Pickup: 15 * time.Minute}
)

func searching() delivery.Delivery {
	return delivery.New(uuid.New(), delivery.Request{RequestedAt: start}, timeouts, start)
}

func assigned(t *testing.T, driver string) delivery.Delivery {
	t.Helper()
	d := searching()
	if _, err := d.Assign(driver, timeouts, start); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheSearchCountsFromTheRequest(t *testing.T) {
	late := start.Add(time.Hour)
	d := delivery.New(uuid.New(), delivery.Request{RequestedAt: start}, timeouts, late)
	if !d.Deadline.Equal(start.Add(timeouts.Search)) || !d.NextAttempt.Equal(late) {
		t.Fatalf("deadline %s, next attempt %s", d.Deadline, d.NextAttempt)
	}
}

func TestTheSearchGivesUpOnce(t *testing.T) {
	d := searching()
	end := start.Add(timeouts.Search)
	if _, err := d.GiveUp(end.Add(-time.Nanosecond)); !errors.Is(err, delivery.ErrNotExpired) {
		t.Fatalf("too early: %v", err)
	}
	if event, err := d.GiveUp(end); err != nil || event != (delivery.NoDriverAvailable{}) {
		t.Fatalf("got %#v, %v", event, err)
	}
	if _, err := d.GiveUp(end); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("gave up twice: %v", err)
	}
	if _, err := d.Assign("ana", timeouts, end); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("assigned after giving up: %v", err)
	}
}

func TestDriverWhoDoesNotPickUpIsReplaced(t *testing.T) {
	d := assigned(t, "ana")
	end := start.Add(timeouts.Pickup)
	if _, err := d.TakeBack(end.Add(-time.Nanosecond)); !errors.Is(err, delivery.ErrNotExpired) {
		t.Fatalf("too early: %v", err)
	}
	if _, err := d.TakeBack(end); err != nil || d.Status != delivery.StatusSearching || d.Active() {
		t.Fatalf("got %+v, %v", d, err)
	}
	if _, err := d.GiveUp(end.Add(24 * time.Hour)); !errors.Is(err, delivery.ErrNotExpired) {
		t.Errorf("the second search has a deadline: %v", err)
	}
	if ranked := d.Rank([]string{"ana", "bia", "caio"}); !slices.Equal(ranked, []string{"bia", "caio", "ana"}) {
		t.Errorf("order of preference is %v", ranked)
	}
	if event, err := d.Assign("bia", timeouts, end); err != nil || event != (delivery.Assigned{DriverID: "bia"}) {
		t.Errorf("got %#v, %v", event, err)
	}
	if _, err := d.ConfirmPickup("ana", end); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("picked up by the former driver: %v", err)
	}
}

func TestFormerDriverWhoGetsTheDeliveryBackIsTheCurrentOne(t *testing.T) {
	d := assigned(t, "ana")
	now := start
	for range 2 {
		now = now.Add(timeouts.Pickup)
		if _, err := d.TakeBack(now); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(d.FormerDrivers, []string{"ana"}) {
			t.Fatalf("former drivers are %v", d.FormerDrivers)
		}
		if event, err := d.Assign("ana", timeouts, now); err != nil || event != (delivery.Assigned{DriverID: "ana"}) {
			t.Fatalf("got %#v, %v", event, err)
		}
		if len(d.FormerDrivers) != 0 {
			t.Fatalf("the current driver is also a former one: %v", d.FormerDrivers)
		}
	}
	if event, err := d.ConfirmPickup("ana", now); err != nil || event != (delivery.PickedUp{}) {
		t.Errorf("got %#v, %v", event, err)
	}
}

func TestOnlyAnUnfinishedDeliveryIsCancelled(t *testing.T) {
	for status, want := range map[delivery.Status]error{
		delivery.StatusSearching: nil,
		delivery.StatusAssigned:  nil,
		delivery.StatusPickedUp:  nil, // the refund was already on its way
		delivery.StatusCompleted: delivery.ErrWrongStatus,
		delivery.StatusFailed:    delivery.ErrWrongStatus,
		delivery.StatusCancelled: delivery.ErrWrongStatus,
	} {
		d := assigned(t, "ana")
		d.Status = status
		if event, err := d.Cancel(start); !errors.Is(err, want) || event != nil {
			t.Errorf("%s: got %#v, %v, want %v", status, event, err, want)
		}
		if want == nil && (d.Status != delivery.StatusCancelled || !d.Deadline.IsZero()) {
			t.Errorf("%s: got %+v", status, d)
		}
	}
}

func TestLocationOutOfTheMap(t *testing.T) {
	for _, l := range []delivery.Location{{91, 0}, {0, -181}, {math.NaN(), 0}, {0, math.Inf(1)}} {
		if l.Valid() {
			t.Errorf("%v is valid", l)
		}
	}
	if !(delivery.Location{Latitude: -23.55, Longitude: -46.63}).Valid() {
		t.Error("São Paulo is invalid")
	}
}

func TestTheWholeDelivery(t *testing.T) {
	d := assigned(t, "ana")
	step := func(name string, action func(string, time.Time) (delivery.Event, error), want delivery.Event) {
		t.Helper()
		if event, err := action("ana", start); err != nil || event != want {
			t.Errorf("%s: got %#v, %v, want %#v", name, event, err, want)
		}
	}
	arrive := func(string, time.Time) (delivery.Event, error) { return d.Arrive(start) }

	if _, err := arrive("", start); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("arrived without the order: %v", err)
	}
	if _, err := d.ConfirmDelivery("ana", start); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("delivered without the order: %v", err)
	}
	step("pickup", d.ConfirmPickup, delivery.PickedUp{})
	step("repeated pickup", d.ConfirmPickup, nil)
	step("arrival", arrive, delivery.DriverNearby{})
	step("repeated arrival", arrive, nil)
	if _, err := d.TakeBack(start.Add(24 * time.Hour)); !errors.Is(err, delivery.ErrWrongStatus) {
		t.Errorf("replaced a driver who has the order: %v", err)
	}
	step("delivery", d.ConfirmDelivery, delivery.Completed{})
	step("repeated delivery", d.ConfirmDelivery, nil)
	step("late pickup", d.ConfirmPickup, nil)
	if d.Status != delivery.StatusCompleted || d.Active() {
		t.Errorf("got %+v", d)
	}
}
