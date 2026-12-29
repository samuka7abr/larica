//go:build chaos

package chaos_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// outage stops a service for that long, under load, and starts it again.
// during checks that the failure was felt, while the service is still down.
func outage(t *testing.T, l *load, service string, duration time.Duration, during func()) {
	t.Helper()
	l.waitAccepted(t, 5)
	restore := restorer(t, service)
	compose(t, nil, "stop", service)
	requireDown(t, service)
	end := time.After(duration)
	during()
	select {
	case <-end:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	requireDown(t, service)
	restore()
}

func TestPaymentDown(t *testing.T) {
	l := startLoad(t)
	outage(t, l, "payment", time.Minute, func() {
		id := l.waitAccepted(t, 1)
		_, _, status, err := call(t.Context(), http.MethodGet, "/orders/"+id.String(), l.bearer, "")
		if err != nil || status == "delivered" || status == "cancelled" {
			t.Fatalf("order created without Payment is %q, %v: the failure had no effect", status, err)
		}
	})
	l.verify(t, true)
}

// Whatever was not confirmed by a service that dies is processed again, with no
// effect twice.
func TestServiceKilled(t *testing.T) {
	for _, tt := range []struct {
		service string
		// allNotices is false when the positions stop with the service.
		allNotices bool
	}{
		{"order", true},
		{"payment", true},
		{"restaurant", true},
		{"delivery", false},
		{"realtime", true},
		{"simulator", false},
	} {
		t.Run(tt.service, func(t *testing.T) {
			l := startLoad(t)
			l.waitAccepted(t, 20)
			restore := restorer(t, tt.service)
			compose(t, nil, "kill", "--signal", "SIGKILL", tt.service)
			requireDown(t, tt.service)
			select {
			case <-time.After(10 * time.Second):
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			}
			restore()
			l.verify(t, tt.allNotices)
		})
	}
}

// Every service is stopped and started again, one after the other, as a new
// version of the whole system would do.
func TestRollingRestart(t *testing.T) {
	l := startLoad(t)
	l.waitAccepted(t, 10)
	for _, service := range []string{"order", "payment", "restaurant", "delivery", "notification", "realtime", "simulator"} {
		restore := restorer(t, service)
		compose(t, nil, "restart", service)
		restore()
		l.waitAccepted(t, 2)
	}
	// The positions of the drivers stop with delivery and with the simulator.
	l.verify(t, false)
}

func TestKafkaDown(t *testing.T) {
	l := startLoad(t)
	orders := database(t, "order")
	outage(t, l, "kafka", time.Minute, func() {
		// Orders are still accepted, and their events wait in the outbox.
		l.waitAccepted(t, 5)
		testenv.Eventually(t, 30*time.Second, func() error {
			var waiting int
			err := orders.QueryRow(t.Context(), "SELECT count(*) FROM outbox WHERE published_at IS NULL").Scan(&waiting)
			if err == nil && waiting < 5 {
				err = fmt.Errorf("only %d events waiting in the outbox of Order", waiting)
			}
			return err
		})
	})
	l.verify(t, true)
}

func TestPostgresDown(t *testing.T) {
	l := startLoad(t)
	outage(t, l, "postgres", 30*time.Second, func() {
		_, before := l.counts()
		testenv.Eventually(t, 20*time.Second, func() error {
			if _, failed := l.counts(); failed <= before {
				return fmt.Errorf("no request failed: the failure had no effect")
			}
			return nil
		})
	})
	// Positions are recorded in Postgres, so some notices can be lost.
	l.verify(t, false)
}
