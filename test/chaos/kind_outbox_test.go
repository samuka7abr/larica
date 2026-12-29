//go:build kindchaos

package chaos_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// relayPod returns the replica whose relay holds the advisory lock, which is the
// only one that publishes (outbox.relayLock).
func relayPod(t *testing.T, db *pgxpool.Pool, replicas []pod) (pod, error) {
	t.Helper()
	var address string
	err := queryOne(t, db, &address, `
		SELECT host(a.client_addr) FROM pg_locks l
		JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE l.locktype = 'advisory' AND l.objid = 7266001 AND l.granted
		  AND a.datname = current_database()`)
	if err != nil {
		return pod{}, fmt.Errorf("find who holds the lock: %w", err)
	}
	for _, p := range replicas {
		if p.ip == address {
			return p, nil
		}
	}
	return pod{}, fmt.Errorf("the lock is held from %s, which is none of the pods", address)
}

func TestKindRelayPodKilled(t *testing.T) {
	for _, service := range publishers {
		t.Run(service, func(t *testing.T) {
			requireReplicas(t)
			db := database(t, service)
			l := startLoad(t)
			l.waitAccepted(t, 10)

			replicas := pods(t, of(service))
			leader, err := relayPod(t, db, replicas)
			if err != nil {
				t.Fatal(err)
			}
			killed := time.Now()
			kubectl(t, "delete", "pod", leader.name, "--force", "--grace-period", "0")

			var next pod
			testenv.Eventually(t, time.Minute, func() (err error) {
				if next, err = relayPod(t, db, pods(t, of(service))); err != nil {
					return err
				}
				if next.uid == leader.uid {
					return fmt.Errorf("%s still holds the lock", leader.name)
				}
				return nil
			})
			// The other replica, or the pod that replaces the killed one:
			// whichever asks first once the lock is free.
			who := "the replacement"
			for _, p := range replicas {
				if p.uid == next.uid {
					who = "the other replica"
				}
			}
			t.Logf("the outbox of %s went to %s, %s, after %s", leader.name, who, next.name, time.Since(killed).Round(100*time.Millisecond))
			waitReplaced(t, of(service), 2, leader)
			// The positions of the drivers stop with a replica of delivery.
			l.verify(t, service != "delivery")
		})
	}
}
