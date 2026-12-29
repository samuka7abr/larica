//go:build e2e

package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// workload is how a deployment was before a scenario changed it.
type workload struct {
	Replicas int
	Env      json.RawMessage
}

// workloads has them by service. Every change is undone at the end of its test,
// so what was read before the first one stays true.
var workloads = map[string]workload{}

func inLarica(t *testing.T, arguments ...string) string {
	t.Helper()
	return kubectl(t, append([]string{"--namespace", "larica"}, arguments...)...)
}

// remember keeps how the service is, and puts it back at the end of the test.
func remember(t *testing.T, service string) {
	t.Helper()
	if _, ok := workloads[service]; !ok {
		var deployment struct {
			Spec struct {
				Replicas int
				Template struct {
					Spec struct {
						Containers []struct{ Env json.RawMessage }
					}
				}
			}
		}
		output := inLarica(t, "get", "deployment", service, "--output", "json")
		if err := json.Unmarshal([]byte(output), &deployment); err != nil {
			t.Fatal(err)
		}
		workloads[service] = workload{deployment.Spec.Replicas, deployment.Spec.Template.Spec.Containers[0].Env}
	}
	t.Cleanup(func() { clusterReset(t, service) })
}

func clusterConfigure(t *testing.T, service string, environment ...string) {
	t.Helper()
	remember(t, service)
	inLarica(t, append([]string{"set", "env", "deployment/" + service}, environment...)...)
	settle(t, service)
}

func clusterStop(t *testing.T, service string) {
	t.Helper()
	remember(t, service)
	inLarica(t, "scale", "deployment/"+service, "--replicas", "0")
	settle(t, service)
}

func clusterReset(t *testing.T, service string) {
	t.Helper()
	before := workloads[service]
	patch, err := json.Marshal([]map[string]any{
		{"op": "replace", "path": "/spec/replicas", "value": before.Replicas},
		{"op": "replace", "path": "/spec/template/spec/containers/0/env", "value": before.Env},
	})
	if err != nil {
		t.Fatal(err)
	}
	inLarica(t, "patch", "deployment", service, "--type", "json", "--patch", string(patch))
	settle(t, service)
}

func podsOf(t *testing.T, service string) []string {
	t.Helper()
	return strings.Fields(inLarica(t, "get", "pods", "--selector", "app.kubernetes.io/name="+service, "--output", "name"))
}

// settle waits until the pods of the service are only the ones of its last
// change: an old one could still read events with the old configuration.
func settle(t *testing.T, service string) {
	t.Helper()
	inLarica(t, "rollout", "status", "deployment/"+service, "--timeout", "3m")
	replicas, err := strconv.Atoi(inLarica(t, "get", "deployment", service, "--output", "jsonpath={.spec.replicas}"))
	if err != nil {
		t.Fatal(err)
	}
	await(t, func() error {
		if got := len(podsOf(t, service)); got != replicas {
			return fmt.Errorf("%d pods of %s, want %d", got, service, replicas)
		}
		return nil
	})
	if replicas > 0 && (service == "order" || service == "restaurant") {
		waitPrices(t)
	}
}

// await is testenv.Eventually, but also works during the cleanup of a test,
// when the context of the test is already canceled.
func await(t *testing.T, condition func() error) {
	t.Helper()
	deadline := time.After(patience)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		err := condition()
		if err == nil {
			return
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("after %s: %v", patience, err)
		}
	}
}

// waitPrices waits until Order reaches Restaurant, through the gateway, by
// asking for an item that does not exist, which creates no order.
func waitPrices(t *testing.T) {
	t.Helper()
	await(t, func() error {
		code, _ := orderItem(t, "nothing")
		if code >= http.StatusInternalServerError {
			return fmt.Errorf("got %d", code)
		}
		return nil
	})
}

// clusterRestart kills the containers where they are, so the pods and their
// logs stay, and waits until the kubelet started them again.
func clusterRestart(t *testing.T, service string) {
	t.Helper()
	for _, name := range podsOf(t, service) {
		pod := strings.TrimPrefix(name, "pod/")
		restarts := func() string {
			return inLarica(t, "get", "pod", pod, "--output",
				"jsonpath={.status.containerStatuses[0].restartCount} {.status.containerStatuses[0].ready}")
		}
		before, _, _ := strings.Cut(restarts(), " ")
		container := strings.TrimSpace(run(t, "docker", "exec", node, "crictl", "ps", "--quiet",
			"--label", "io.kubernetes.pod.name="+pod))
		run(t, "docker", "exec", node, "crictl", "stop", "--timeout", "10", container)
		await(t, func() error {
			after, ready, _ := strings.Cut(restarts(), " ")
			if after == before || ready != "true" {
				return fmt.Errorf("%s has %s restarts and is ready: %s", pod, after, ready)
			}
			return nil
		})
	}
}

func clusterLogs(t *testing.T, service string) string {
	t.Helper()
	var all strings.Builder
	for _, pod := range podsOf(t, service) {
		restarts := inLarica(t, "get", pod, "--output", "jsonpath={.status.containerStatuses[0].restartCount}")
		if restarts != "0" {
			all.WriteString(inLarica(t, "logs", pod, "--previous"))
		}
		all.WriteString(inLarica(t, "logs", pod))
	}
	return all.String()
}
