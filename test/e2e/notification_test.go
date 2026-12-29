//go:build e2e

package e2e_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// The notices of an order that is delivered, sorted.
var deliveredKinds = []string{
	"accepted", "delivered", "driver_nearby", "driver_on_the_way", "out_for_delivery", "payment_approved",
}

func notificationDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	address := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword("notification", os.Getenv("NOTIFICATION_DB_PASSWORD")),
		Host:   "localhost:5432", Path: "notification", RawQuery: "sslmode=disable",
	}
	return testenv.Pool(t, address.String())
}

// waitNotices waits until every order has one notice of each kind and none is
// still to be sent, and returns those that were sent, as "order_id:kind".
func waitNotices(t *testing.T, db *pgxpool.Pool, ids []string) (sent []string) {
	t.Helper()
	testenv.Eventually(t, patience, func() error {
		rows, err := db.Query(t.Context(),
			"SELECT order_id::text, kind, state FROM notifications WHERE order_id::text = ANY($1) ORDER BY order_id, kind", ids)
		if err != nil {
			return err
		}
		kinds := map[string][]string{}
		sent = sent[:0]
		var id, kind, state string
		var pending []string
		_, err = pgx.ForEachRow(rows, []any{&id, &kind, &state}, func() error {
			kinds[id] = append(kinds[id], kind)
			switch {
			case state == "sent":
				sent = append(sent, id+":"+kind)
			case state == "pending" || kind == "delivered":
				// The last notice is never overtaken, so it is never skipped.
				pending = append(pending, id+":"+kind+" is "+state)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !slices.Equal(kinds[id], deliveredKinds) {
				return fmt.Errorf("order %s has notices %v", id, kinds[id])
			}
		}
		if len(pending) > 0 {
			return fmt.Errorf("not sent yet: %v", pending)
		}
		return nil
	})
	return sent
}

// deliveries returns how many times the provider delivered each notice, read
// from its log, which outlives a restart of the container.
func deliveries(t *testing.T) map[string]int {
	t.Helper()
	command := exec.CommandContext(t.Context(), "docker", "compose", "logs", "--no-log-prefix", "notification")
	command.Dir = "../.."
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for lines := bufio.NewScanner(strings.NewReader(string(output))); lines.Scan(); {
		var line struct {
			Msg     string `json:"msg"`
			OrderID string `json:"order_id"`
			Kind    string `json:"kind"`
		}
		if json.Unmarshal(lines.Bytes(), &line) == nil && line.Msg == "notification delivered" {
			count[line.OrderID+":"+line.Kind]++
		}
	}
	return count
}

func TestDeliveredOrderHasOneNoticeOfEachKind(t *testing.T) {
	ids := createOrders(t, 3)
	if got := waitFinal(t, patience, ids); got["delivered"] != len(ids) {
		t.Fatalf("got %v", got)
	}
	sent := waitNotices(t, notificationDatabase(t), ids)
	for _, notice := range sent {
		testenv.Eventually(t, patience, func() error {
			if n := deliveries(t)[notice]; n != 1 {
				return fmt.Errorf("%s was delivered %d times", notice, n)
			}
			return nil
		})
	}
}

func TestRestartingNotificationDoesNotRepeatNotices(t *testing.T) {
	db := notificationDatabase(t)
	// Slow enough for the restart to happen with notices still to be sent.
	configure(t, "notification", "NOTIFICATION_LATENCY=500ms")
	ids := createOrders(t, 5)
	testenv.Eventually(t, patience, func() error {
		var sent int
		err := db.QueryRow(t.Context(),
			"SELECT count(*) FROM notifications WHERE order_id::text = ANY($1) AND state = 'sent'", ids).Scan(&sent)
		if err != nil || sent == 0 {
			return fmt.Errorf("%d notices sent, %w", sent, err)
		}
		return nil
	})
	compose(t, nil, "restart", "notification")

	if got := waitFinal(t, patience, ids); got["delivered"] != len(ids) {
		t.Fatalf("got %v", got)
	}
	sent := waitNotices(t, db, ids)
	count := deliveries(t)
	for _, notice := range sent {
		// The log is the only trace of a delivery, and a process stopped
		// between the two cannot be told apart, so only repeats fail here.
		if count[notice] > 1 {
			t.Errorf("%s was delivered %d times", notice, count[notice])
		}
	}
}
