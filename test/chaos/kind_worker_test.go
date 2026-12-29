//go:build kindchaos

package chaos_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// available returns how many replicas of each service can take requests now.
func available(t *testing.T) map[string]int {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct{ Name string }
			Status   struct{ AvailableReplicas int }
		}
	}
	output := kubectl(t, "get", "deployments", "--output", "json")
	if err := json.Unmarshal([]byte(output), &list); err != nil {
		t.Errorf("deployments: %v\n%s", err, output)
	}
	replicas := map[string]int{}
	for _, item := range list.Items {
		replicas[item.Metadata.Name] = item.Status.AvailableReplicas
	}
	return replicas
}

// watchAvailable keeps the lowest number of available replicas of each service
// until stop is called.
func watchAvailable(t *testing.T) (stop func() map[string]int) {
	t.Helper()
	lowest := available(t)
	stopping := make(chan struct{})
	var watching sync.WaitGroup
	watching.Go(func() {
		for {
			select {
			case <-stopping:
				return
			case <-time.After(200 * time.Millisecond):
			}
			for name, n := range available(t) {
				lowest[name] = min(lowest[name], n)
			}
		}
	})
	stopOnce := sync.OnceFunc(func() { close(stopping); watching.Wait() })
	t.Cleanup(stopOnce)
	return func() map[string]int { stopOnce(); return lowest }
}

// The volumes of Postgres and Kafka are of one worker, so the drain is of the
// other, with both replicas of every service on it. Without the
// PodDisruptionBudget they would be evicted together.
func TestKindWorkerDrained(t *testing.T) {
	requireReplicas(t)
	data := pods(t, of("postgres"))[0].node
	drained := "larica-chaos-worker"
	if data == drained {
		drained = "larica-chaos-worker2"
	}
	t.Cleanup(func() {
		kubectl(t, "uncordon", data)
		kubectl(t, "uncordon", drained)
	})

	kubectl(t, "cordon", data)
	for _, service := range replicated {
		old := pods(t, of(service))
		kubectl(t, "rollout", "restart", "deployment/"+service)
		kubectl(t, "rollout", "status", "deployment/"+service, "--timeout", "3m")
		for _, p := range waitReplaced(t, of(service), 2, old...) {
			if p.node != drained {
				t.Fatalf("%s is on %s, want both replicas on %s", p.name, p.node, drained)
			}
		}
	}
	kubectl(t, "uncordon", data)

	l := startLoad(t)
	l.waitAccepted(t, 10)
	stop := watchAvailable(t)
	started := time.Now()
	output := kubectl(t, "drain", drained, "--ignore-daemonsets", "--delete-emptydir-data", "--timeout", "5m")
	t.Logf("%s drained in %s", drained, time.Since(started).Round(time.Second))
	lowest := stop()

	if !strings.Contains(output, "violate the pod's disruption budget") {
		t.Errorf("no eviction was refused, so the budget had no part:\n%s", output)
	}
	for _, service := range replicated {
		t.Logf("%s: at least %d replicas available during the drain", service, lowest[service])
		if lowest[service] < 1 {
			t.Errorf("%s had no replica available during the drain", service)
		}
		for _, p := range waitReplaced(t, of(service), 2) {
			if p.node != data {
				t.Errorf("%s is on %s after the drain of %s", p.name, p.node, drained)
			}
		}
	}
	kubectl(t, "uncordon", drained)
	// The drivers leave with delivery and with the simulator.
	l.verify(t, false)
}
