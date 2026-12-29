//go:build e2e || kind

package e2e_test

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// node is the node of the kind cluster: E2E_CLUSTER names another one than
// that of "make kind".
var node = cmp.Or(os.Getenv("E2E_CLUSTER"), "larica") + "-control-plane"

// run runs a command at the root of the repository. It also works during the
// cleanup of a test.
func run(t *testing.T, name string, arguments ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 6*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, name, arguments...)
	command.Dir = "../.."
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, arguments, err, stderr.String())
	}
	return string(output)
}

// kubectl is the one inside the node, so nothing has to be installed.
func kubectl(t *testing.T, arguments ...string) string {
	t.Helper()
	return run(t, "docker", append([]string{"exec", node, "kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf"}, arguments...)...)
}
