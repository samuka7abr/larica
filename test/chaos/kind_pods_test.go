//go:build kindchaos

package chaos_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// volumeOf returns the volume bound to the claim of the pods of the selector.
func volumeOf(t *testing.T, selector string) string {
	t.Helper()
	claim := kubectl(t, "get", "pod", "--selector", selector, "--output",
		"jsonpath={.items[0].spec.volumes[*].persistentVolumeClaim.claimName}")
	return kubectl(t, "get", "pvc", strings.TrimSpace(claim), "--output", "jsonpath={.spec.volumeName}")
}

// Kafka and Postgres have one replica and a volume: the pod comes back, with
// what it had.
func TestKindStatefulPodDeleted(t *testing.T) {
	t.Run("kafka", func(t *testing.T) {
		requireReplicas(t)
		orders := database(t, "order")
		deletePod(t, "strimzi.io/name=larica-kafka", true, func() {
			// The orders accepted meanwhile wait in the outbox.
			testenv.Eventually(t, time.Minute, func() error {
				var waiting int
				err := queryOne(t, orders, &waiting, `SELECT count(*) FROM outbox
					WHERE published_at IS NULL AND created_at < now() - interval '3 seconds'`)
				if err != nil {
					return err
				}
				if waiting == 0 {
					return fmt.Errorf("nothing waits in the outbox: the failure had no effect")
				}
				return nil
			})
		})
	})
	t.Run("postgres", func(t *testing.T) {
		requireReplicas(t)
		orders := database(t, "order")
		started := func() (at time.Time, err error) {
			err = queryOne(t, orders, &at, "SELECT pg_postmaster_start_time()")
			return at, err
		}
		before, err := started()
		if err != nil {
			t.Fatal(err)
		}
		// The positions of the drivers are refused without Postgres.
		deletePod(t, of("postgres"), false, func() {
			testenv.Eventually(t, settle, func() error {
				after, err := started()
				if err != nil {
					return err
				}
				if !after.After(before) {
					return fmt.Errorf("Postgres has not restarted")
				}
				return nil
			})
		})
	})
}

// deletePod kills the only pod of the selector under load, waits for the next
// one and judges the system. during checks that the failure was felt.
func deletePod(t *testing.T, selector string, allNotices bool, during func()) {
	t.Helper()
	l := startLoad(t)
	l.waitAccepted(t, 10)
	volume := volumeOf(t, selector)
	old := pods(t, selector)
	if len(old) != 1 {
		t.Fatalf("got %d pods of %s, want 1", len(old), selector)
	}
	deleted := time.Now()
	kubectl(t, "delete", "pod", old[0].name, "--force", "--grace-period", "0")
	during()
	waitReplaced(t, selector, 1, old...)
	t.Logf("another pod of %s was ready %s after the delete", selector, time.Since(deleted).Round(time.Second))
	if got := volumeOf(t, selector); got != volume {
		t.Fatalf("the pod came back with the volume %q, want %q", got, volume)
	}
	l.verify(t, allNotices)
}

func TestKindRollingRestart(t *testing.T) {
	requireReplicas(t)
	l := startLoad(t)
	l.waitAccepted(t, 10)
	for _, service := range append(replicated, "simulator") {
		old := pods(t, of(service))
		kubectl(t, "rollout", "restart", "deployment/"+service)
		kubectl(t, "rollout", "status", "deployment/"+service, "--timeout", "3m")
		waitReplaced(t, of(service), len(old), old...)
	}
	// The drivers leave with delivery and with the simulator.
	l.verify(t, false)
}
