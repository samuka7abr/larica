//go:build kindchaos

// The failures of the cluster, made only with kubectl (docs/M4.md).
package chaos_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// kubectl is the one inside the node, so nothing has to be installed.
const controlPlane = "larica-chaos-control-plane"

// The services with two replicas. Only the publishers have an outbox.
var (
	publishers = []string{"order", "payment", "restaurant", "delivery"}
	replicated = append([]string{"notification", "realtime"}, publishers...)
)

// How long a pod has to stop and the next one to be ready.
const settle = 3 * time.Minute

// queryOne reads one value and gives up soon: a connection to a pod that was
// deleted can stay open, with no answer, for minutes.
func queryOne(t *testing.T, db *pgxpool.Pool, into any, query string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	return db.QueryRow(ctx, query).Scan(into)
}

// kubectl runs in the namespace of larica and returns what it printed, errors
// included. It also works during the cleanup of a test.
func kubectl(t *testing.T, arguments ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 6*time.Minute)
	defer cancel()
	arguments = append([]string{
		"exec", controlPlane, "kubectl",
		"--kubeconfig", "/etc/kubernetes/admin.conf", "--namespace", "larica",
	}, arguments...)
	var stdout, stderr strings.Builder
	command := exec.CommandContext(ctx, "docker", arguments...)
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Errorf("kubectl %v: %v\n%s%s", arguments[7:], err, &stdout, &stderr)
	}
	return stdout.String() + stderr.String()
}

type pod struct {
	name, uid, ip, node string
	ready               bool
}

// pods returns the pods that match the selector, without those that are going
// away.
func pods(t *testing.T, selector string) []pod {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct{ Name, UID, DeletionTimestamp string }
			Spec     struct{ NodeName string }
			Status   struct {
				PodIP      string
				Conditions []struct{ Type, Status string }
			}
		}
	}
	output := kubectl(t, "get", "pods", "--selector", selector, "--output", "json")
	if err := json.Unmarshal([]byte(output), &list); err != nil {
		t.Fatalf("pods of %s: %v\n%s", selector, err, output)
	}
	var result []pod
	for _, item := range list.Items {
		if item.Metadata.DeletionTimestamp != "" {
			continue
		}
		p := pod{name: item.Metadata.Name, uid: item.Metadata.UID, ip: item.Status.PodIP, node: item.Spec.NodeName}
		for _, condition := range item.Status.Conditions {
			p.ready = p.ready || condition.Type == "Ready" && condition.Status == "True"
		}
		result = append(result, p)
	}
	return result
}

func of(service string) string { return "app.kubernetes.io/name=" + service }

// waitReplaced waits for n ready pods, none of them one of the old ones.
func waitReplaced(t *testing.T, selector string, n int, old ...pod) []pod {
	t.Helper()
	var current []pod
	testenv.Eventually(t, settle, func() error {
		current = pods(t, selector)
		ready := 0
		for _, p := range current {
			for _, o := range old {
				if p.uid == o.uid {
					return fmt.Errorf("%s is still there", p.name)
				}
			}
			if p.ready {
				ready++
			}
		}
		if ready != n {
			return fmt.Errorf("%d pods of %s are ready, want %d", ready, selector, n)
		}
		return nil
	})
	return current
}

// requireReplicas waits for both replicas of every service, so that a test does
// not start on what another one left behind.
func requireReplicas(t *testing.T) {
	t.Helper()
	for _, service := range replicated {
		waitReplaced(t, of(service), 2)
	}
	waitReplaced(t, of("simulator"), 1)
}
