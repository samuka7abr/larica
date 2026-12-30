package domain

import (
	"testing"
	"time"
)

var start = time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)

func TestProgressNeverGoesBack(t *testing.T) {
	progress := Progress{Told: State{Status: StatusPickedUp, Nearby: true}} // told by another instance
	from, to := progress.Advance(State{Status: "preparing"})
	if from != to || to.Status != StatusPickedUp {
		t.Errorf("got from %q to %q", from.Status, to.Status)
	}
	if _, to := progress.Advance(State{Status: StatusPickedUp}); !to.Nearby {
		t.Error("the warning was forgotten, and would be sent again")
	}
	if from, to := progress.Advance(State{Status: StatusDelivered}); from.Status != StatusPickedUp || !to.Final() || to.Nearby {
		t.Errorf("got from %q to %+v", from.Status, to)
	}
}

func TestOnlyNewPositionsWhilePickedUpAreNews(t *testing.T) {
	var progress Progress
	at := func(seconds int) Position {
		return Position{RecordedAt: start.Add(time.Duration(seconds) * time.Second)}
	}
	progress.Advance(State{Status: "driver_assigned"})
	if progress.Tracking() || progress.News(at(1)) {
		t.Error("a position before the pickup is not for the customer")
	}
	progress.Advance(State{Status: StatusPickedUp})
	for _, tt := range []struct {
		seconds int
		want    bool
	}{{1, true}, {1, false}, {0, false}, {2, true}} {
		if got := progress.News(at(tt.seconds)); got != tt.want {
			t.Errorf("position at %ds: got %v", tt.seconds, got)
		}
	}
	progress.Advance(State{Status: StatusDelivered})
	if progress.News(at(3)) {
		t.Error("a position after the delivery is not for the customer")
	}
}
