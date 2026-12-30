package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/restaurant/domain"
)

func TestAnswers(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	accept := func(a *domain.Approval) (bool, error) { return a.Accept(now) }
	reject := func(a *domain.Approval) (bool, error) { return a.Reject(domain.Closed, now) }
	for name, c := range map[string]struct {
		state   domain.ApprovalState
		left    time.Duration
		answer  func(*domain.Approval) (bool, error)
		want    domain.ApprovalState
		changed bool
		err     error
	}{
		"accept":                    {domain.Pending, time.Second, accept, domain.Accepted, true, nil},
		"reject":                    {domain.Pending, time.Second, reject, domain.Rejected, true, nil},
		"accept twice":              {domain.Accepted, time.Second, accept, domain.Accepted, false, nil},
		"accept again, late":        {domain.Accepted, -time.Second, accept, domain.Accepted, false, nil},
		"reject twice":              {domain.Rejected, time.Second, reject, domain.Rejected, false, nil},
		"reject an accepted":        {domain.Accepted, time.Second, reject, domain.Accepted, false, domain.ErrAnswered},
		"accept a rejected":         {domain.Rejected, time.Second, accept, domain.Rejected, false, domain.ErrAnswered},
		"accept a cancelled":        {domain.Cancelled, time.Second, accept, domain.Cancelled, false, domain.ErrCancelled},
		"reject a cancelled":        {domain.Cancelled, time.Second, reject, domain.Cancelled, false, domain.ErrCancelled},
		"accept at the deadline":    {domain.Pending, 0, accept, domain.Pending, false, domain.ErrExpired},
		"reject after the deadline": {domain.Pending, -time.Second, reject, domain.Pending, false, domain.ErrExpired},
	} {
		t.Run(name, func(t *testing.T) {
			a := domain.Approval{State: c.state, ExpiresAt: now.Add(c.left)}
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
	menu := domain.Menu{Items: []domain.Item{{ID: "a", Available: true}, {ID: "b"}}}
	for name, c := range map[string]struct {
		ids  []string
		want bool
	}{
		"available":   {[]string{"a"}, true},
		"unavailable": {[]string{"a", "b"}, false},
		"unknown":     {[]string{"c"}, false},
	} {
		var items []domain.ApprovalItem
		for _, id := range c.ids {
			items = append(items, domain.ApprovalItem{MenuItemID: id})
		}
		if got := menu.Sells(items); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
