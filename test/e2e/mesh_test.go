//go:build kind && mesh

package e2e_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestOrderIsDeliveredInTheMesh(t *testing.T) {
	// A pod that ztunnel does not capture would let the rest pass without a mesh.
	captured := kubectl(t, "get", "pods", "--namespace", "larica", "--field-selector", "status.phase=Running", "--output",
		`jsonpath={range .items[*]}{.metadata.name}={.metadata.annotations.ambient\.istio\.io/redirection}{"\n"}{end}`)
	lines := strings.Fields(captured)
	for _, line := range lines {
		if !strings.HasSuffix(line, "=enabled") {
			t.Errorf("not in the mesh: %s", line)
		}
	}
	for _, want := range []string{"larica-broker-", "postgres-", "order-"} {
		if !strings.Contains(captured, want) {
			t.Errorf("no pod %q among %v", want, lines)
		}
	}
	if got := waitFinal(t, patience, createOrders(t, 10)); got["delivered"] != 10 {
		t.Fatalf("got %v", got)
	}
}

// The strict mode is what stops the pod: without it, the same request passes.
func TestPodOutsideTheMeshDoesNotReachOrder(t *testing.T) {
	const strict = "../../deploy/mesh/strict.yaml"
	kubectl(t, "create", "namespace", "outside")
	t.Cleanup(func() {
		_ = exec.Command("docker", "exec", node, "kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf", //nolint:noctx // runs after the test
			"delete", "namespace", "outside", "--wait=false").Run()
	})
	// An image that is already in the node, with a wget.
	kubectl(t, "run", "probe", "--namespace", "outside", "--image", "redis:8.12.2-alpine", "--restart", "Never",
		"--command", "--", "sleep", "600")
	kubectl(t, "wait", "pod/probe", "--namespace", "outside", "--for", "condition=Ready", "--timeout", "2m")

	reach := func() error {
		output, err := exec.CommandContext(t.Context(), "docker", "exec", node, "kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf",
			"exec", "--namespace", "outside", "probe", "--", "wget", "-q", "-O", "-", "-T", "5",
			"http://order.larica:8080/healthz").CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, output)
		}
		return nil
	}
	apply := func(verb string) {
		manifest, err := os.Open(strict)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = manifest.Close() }()
		command := exec.Command("docker", "exec", "-i", node, "kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf", verb, "-f", "-") //nolint:noctx // also runs after the test
		command.Stdin = manifest
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("kubectl %s: %v\n%s", verb, err, output)
		}
	}
	refused := func() error {
		if reach() == nil {
			return fmt.Errorf("the pod outside the mesh reached Order")
		}
		return nil
	}

	testenv.Eventually(t, patience, refused)
	apply("delete")
	t.Cleanup(func() { apply("apply") })
	testenv.Eventually(t, patience, reach)
	apply("apply")
	testenv.Eventually(t, patience, refused)
}
