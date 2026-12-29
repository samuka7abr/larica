package restaurant_test

import (
	"errors"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/restaurant"
)

func TestAnswers(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	accept := func(a *restaurant.Approval) (bool, error) { return a.Accept(now) }
	reject := func(a *restaurant.Approval) (bool, error) { return a.Reject(restaurant.Closed, now) }
	for name, c := range map[string]struct {
		state   restaurant.ApprovalState
		left    time.Duration
		answer  func(*restaurant.Approval) (bool, error)
		want    restaurant.ApprovalState
		changed bool
		err     error
	}{
		"accept":                    {restaurant.Pending, time.Second, accept, restaurant.Accepted, true, nil},
		"reject":                    {restaurant.Pending, time.Second, reject, restaurant.Rejected, true, nil},
		"accept twice":              {restaurant.Accepted, time.Second, accept, restaurant.Accepted, false, nil},
		"accept again, late":        {restaurant.Accepted, -time.Second, accept, restaurant.Accepted, false, nil},
		"reject twice":              {restaurant.Rejected, time.Second, reject, restaurant.Rejected, false, nil},
		"reject an accepted":        {restaurant.Accepted, time.Second, reject, restaurant.Accepted, false, restaurant.ErrAnswered},
		"accept a rejected":         {restaurant.Rejected, time.Second, accept, restaurant.Rejected, false, restaurant.ErrAnswered},
		"accept a cancelled":        {restaurant.Cancelled, time.Second, accept, restaurant.Cancelled, false, restaurant.ErrCancelled},
		"reject a cancelled":        {restaurant.Cancelled, time.Second, reject, restaurant.Cancelled, false, restaurant.ErrCancelled},
		"accept at the deadline":    {restaurant.Pending, 0, accept, restaurant.Pending, false, restaurant.ErrExpired},
		"reject after the deadline": {restaurant.Pending, -time.Second, reject, restaurant.Pending, false, restaurant.ErrExpired},
	} {
		t.Run(name, func(t *testing.T) {
			a := restaurant.Approval{State: c.state, ExpiresAt: now.Add(c.left)}
			changed, err := c.answer(&a)
			if changed != c.changed || !errors.Is(err, c.err) || a.State != c.want {
				t.Fatalf("got %v, %v, %s", changed, err, a.State)
			}
			if changed != (a.UpdatedAt.Equal(now)) {
				t.Errorf("updated at %v", a.UpdatedAt)
			}
		})
	}
}

func TestMenuSellsOnlyWhatIsAvailable(t *testing.T) {
	menu := restaurant.Menu{Items: []restaurant.Item{{ID: "a", Available: true}, {ID: "b"}}}
	for name, c := range map[string]struct {
		ids  []string
		want bool
	}{
		"available":   {[]string{"a"}, true},
		"unavailable": {[]string{"a", "b"}, false},
		"unknown":     {[]string{"c"}, false},
	} {
		var items []restaurant.ApprovalItem
		for _, id := range c.ids {
			items = append(items, restaurant.ApprovalItem{MenuItemID: id})
		}
		if got := menu.Sells(items); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
