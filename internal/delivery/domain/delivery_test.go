package domain_test

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/delivery/domain"
)

var (
	start    = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	timeouts = domain.Timeouts{Search: 2 * time.Minute, Pickup: 15 * time.Minute}
)

func searching() domain.Delivery {
	return domain.New(uuid.New(), domain.Request{RequestedAt: start}, timeouts, start)
}

func assigned(t *testing.T, driver string) domain.Delivery {
	t.Helper()
	d := searching()
	if _, err := d.Assign(driver, timeouts, start); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheSearchCountsFromTheRequest(t *testing.T) {
	late := start.Add(time.Hour)
	d := domain.New(uuid.New(), domain.Request{RequestedAt: start}, timeouts, late)
	if !d.Deadline.Equal(start.Add(timeouts.Search)) || !d.NextAttempt.Equal(late) {
		t.Fatalf("deadline %s, next attempt %s", d.Deadline, d.NextAttempt)
	}
}

func TestTheSearchGivesUpOnce(t *testing.T) {
	d := searching()
	end := start.Add(timeouts.Search)
	if _, err := d.GiveUp(end.Add(-time.Nanosecond)); !errors.Is(err, domain.ErrNotExpired) {
		t.Fatalf("too early: %v", err)
	}
	if event, err := d.GiveUp(end); err != nil || event != (domain.NoDriverAvailable{}) {
		t.Fatalf("got %#v, %v", event, err)
	}
	if _, err := d.GiveUp(end); !errors.Is(err, domain.ErrWrongStatus) {
		t.Errorf("gave up twice: %v", err)
	}
	if _, err := d.Assign("ana", timeouts, end); !errors.Is(err, domain.ErrWrongStatus) {
		t.Errorf("assigned after giving up: %v", err)
	}
}

func TestDriverWhoDoesNotPickUpIsReplaced(t *testing.T) {
	d := assigned(t, "ana")
	end := start.Add(timeouts.Pickup)
	if _, err := d.TakeBack(end.Add(-time.Nanosecond)); !errors.Is(err, domain.ErrNotExpired) {
		t.Fatalf("too early: %v", err)
	}
	if _, err := d.TakeBack(end); err != nil || d.Status != domain.StatusSearching || d.Active() {
		t.Fatalf("got %+v, %v", d, err)
	}
	if _, err := d.GiveUp(end.Add(24 * time.Hour)); !errors.Is(err, domain.ErrNotExpired) {
		t.Errorf("the second search has a deadline: %v", err)
	}
	if ranked := d.Rank([]string{"ana", "bia", "caio"}); !slices.Equal(ranked, []string{"bia", "caio", "ana"}) {
		t.Errorf("order of preference is %v", ranked)
	}
	if event, err := d.Assign("bia", timeouts, end); err != nil || event != (domain.Assigned{DriverID: "bia"}) {
		t.Errorf("got %#v, %v", event, err)
	}
	if _, err := d.ConfirmPickup("ana", end); !errors.Is(err, domain.ErrWrongStatus) {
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
		if event, err := d.Assign("ana", timeouts, now); err != nil || event != (domain.Assigned{DriverID: "ana"}) {
			t.Fatalf("got %#v, %v", event, err)
		}
		if len(d.FormerDrivers) != 0 {
			t.Fatalf("the current driver is also a former one: %v", d.FormerDrivers)
		}
	}
	if event, err := d.ConfirmPickup("ana", now); err != nil || event != (domain.PickedUp{}) {
		t.Errorf("got %#v, %v", event, err)
	}
}

func TestOnlyAnUnfinishedDeliveryIsCancelled(t *testing.T) {
	for status, want := range map[domain.Status]error{
		domain.StatusSearching: nil,
		domain.StatusAssigned:  nil,
		domain.StatusPickedUp:  nil, // the refund was already on its way
		domain.StatusCompleted: domain.ErrWrongStatus,
		domain.StatusFailed:    domain.ErrWrongStatus,
		domain.StatusCancelled: domain.ErrWrongStatus,
	} {
		d := assigned(t, "ana")
		d.Status = status
		if event, err := d.Cancel(start); !errors.Is(err, want) || event != nil {
			t.Errorf("%s: got %#v, %v, want %v", status, event, err, want)
		}
		if want == nil && (d.Status != domain.StatusCancelled || !d.Deadline.IsZero()) {
			t.Errorf("%s: got %+v", status, d)
		}
	}
}

func TestLocationOutOfTheMap(t *testing.T) {
	for _, l := range []domain.Location{{91, 0}, {0, -181}, {math.NaN(), 0}, {0, math.Inf(1)}} {
		if l.Valid() {
			t.Errorf("%v is valid", l)
		}
	}
	if !(domain.Location{Latitude: -23.55, Longitude: -46.63}).Valid() {
		t.Error("São Paulo is invalid")
	}
}

func TestTheWholeDelivery(t *testing.T) {
	d := assigned(t, "ana")
	step := func(name string, action func(string, time.Time) (domain.Event, error), want domain.Event) {
		t.Helper()
		if event, err := action("ana", start); err != nil || event != want {
			t.Errorf("%s: got %#v, %v, want %#v", name, event, err, want)
		}
	}
	arrive := func(string, time.Time) (domain.Event, error) { return d.Arrive(start) }

	if _, err := arrive("", start); !errors.Is(err, domain.ErrWrongStatus) {
		t.Errorf("arrived without the order: %v", err)
	}
	if _, err := d.ConfirmDelivery("ana", start); !errors.Is(err, domain.ErrWrongStatus) {
		t.Errorf("delivered without the order: %v", err)
	}
	step("pickup", d.ConfirmPickup, domain.PickedUp{})
	step("repeated pickup", d.ConfirmPickup, nil)
	step("arrival", arrive, domain.DriverNearby{})
	step("repeated arrival", arrive, nil)
	if _, err := d.TakeBack(start.Add(24 * time.Hour)); !errors.Is(err, domain.ErrWrongStatus) {
		t.Errorf("replaced a driver who has the order: %v", err)
	}
	step("delivery", d.ConfirmDelivery, domain.Completed{})
	step("repeated delivery", d.ConfirmDelivery, nil)
	step("late pickup", d.ConfirmPickup, nil)
	if d.Status != domain.StatusCompleted || d.Active() {
		t.Errorf("got %+v", d)
	}
}
