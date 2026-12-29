//go:build e2e

// What the scenarios do to the system they run against: Docker Compose or, with
// E2E_CLUSTER set, the cluster of "make kind-scenarios".
package e2e_test

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

var inCluster = os.Getenv("E2E_CLUSTER") != ""

func compose(t *testing.T, environment []string, arguments ...string) string {
	t.Helper()
	command := exec.CommandContext(context.WithoutCancel(t.Context()), "docker", append([]string{"compose"}, arguments...)...)
	command.Dir = "../.."
	command.Env = append(os.Environ(), environment...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("docker compose %v: %v\n%s", arguments, err, output)
	}
	return string(output)
}

func composeUp(t *testing.T, service string, environment ...string) {
	t.Helper()
	compose(t, environment, "up", "--detach", "--no-build", "--no-deps", "--wait", service)
}

// configure restarts a service with the variables, until the end of the test.
func configure(t *testing.T, service string, environment ...string) {
	t.Helper()
	if inCluster {
		clusterConfigure(t, service, environment...)
		return
	}
	composeUp(t, service, environment...)
	t.Cleanup(func() { composeUp(t, service) })
}

// stopService stops a service until startService, or the end of the test.
func stopService(t *testing.T, service string) {
	t.Helper()
	if inCluster {
		clusterStop(t, service)
		return
	}
	t.Cleanup(func() { composeUp(t, service) })
	compose(t, nil, "stop", service)
}

// startService starts a stopped service, with its default configuration.
func startService(t *testing.T, service string) {
	t.Helper()
	if inCluster {
		clusterReset(t, service)
		return
	}
	composeUp(t, service)
}

// restartService stops the processes of a service and starts them again, and
// keeps what they logged.
func restartService(t *testing.T, service string) {
	t.Helper()
	if inCluster {
		clusterRestart(t, service)
		return
	}
	compose(t, nil, "restart", service)
}

// redisCLI runs redis-cli where Redis runs, with its password or without.
func redisCLI(t *testing.T, password bool, arguments ...string) (string, error) {
	t.Helper()
	command := []string{"compose", "exec", "-T"}
	if !password {
		command = append(command, "-e", "REDISCLI_AUTH=")
	}
	command = append(command, "redis", "redis-cli")
	if inCluster {
		command = []string{"exec", node, "kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf",
			"exec", "--namespace", "larica", "deployment/redis", "--", "env"}
		if !password {
			command = append(command, "REDISCLI_AUTH=")
		}
		command = append(command, "redis-cli")
	}
	run := exec.CommandContext(t.Context(), "docker", slices.Concat(command, arguments)...)
	run.Dir = "../.."
	output, err := run.CombinedOutput()
	return string(output), err
}

func flushRedis(t *testing.T) {
	t.Helper()
	if output, err := redisCLI(t, true, "-e", "flushall"); err != nil {
		t.Fatalf("flush redis: %v\n%s", err, output)
	}
}

// serviceLogs returns everything that a service logged.
func serviceLogs(t *testing.T, service string) string {
	t.Helper()
	if inCluster {
		return clusterLogs(t, service)
	}
	return compose(t, nil, "logs", "--no-log-prefix", service)
}

// authorizeGrafana signs a request to Grafana, which in the cluster does not let
// anonymous viewers in.
func authorizeGrafana(r *http.Request) {
	if inCluster && strings.HasPrefix(r.URL.String(), grafana) {
		r.SetBasicAuth("admin", os.Getenv("GRAFANA_ADMIN_PASSWORD"))
	}
}
