//go:build e2e

// What the scenarios do to the system they run against, in one place, so that
// they can also run elsewhere than on Docker Compose.
package e2e_test

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"testing"
)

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
	composeUp(t, service, environment...)
	t.Cleanup(func() { composeUp(t, service) })
}

// stopService stops a service until startService, or the end of the test.
func stopService(t *testing.T, service string) {
	t.Helper()
	t.Cleanup(func() { composeUp(t, service) })
	compose(t, nil, "stop", service)
}

// startService starts a stopped service, with its default configuration.
func startService(t *testing.T, service string) {
	t.Helper()
	composeUp(t, service)
}

// restartService stops the processes of a service and starts them again, and
// keeps what they logged.
func restartService(t *testing.T, service string) {
	t.Helper()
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
	return compose(t, nil, "logs", "--no-log-prefix", service)
}
