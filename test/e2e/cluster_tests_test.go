//go:build kind

package e2e_test

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// pipe runs kubectl in the node with a manifest on its input.
func pipe(t *testing.T, manifest string, arguments ...string) string {
	t.Helper()
	command := exec.Command("docker", slices.Concat([]string{"exec", "-i", node, "kubectl", //nolint:noctx // also runs after the test
		"--kubeconfig", "/etc/kubernetes/admin.conf", "--namespace", "larica"}, arguments)...)
	command.Stdin = strings.NewReader(manifest)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", arguments, err, output)
	}
	return string(output)
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// The jobs of docs/ROTEIRO-M4.md, applied as it says, with a small load.
func TestClusterTestJobsRunInTheCluster(t *testing.T) {
	const image = "ghcr.io/samuka7abr/larica-invariants:kind"
	run(t, "docker", "build", "--quiet", "--build-arg", "SERVICE=invariants", "--tag", image, ".")
	kind := strings.Fields(os.Getenv("KIND"))
	run(t, kind[0], append(kind[1:], "load", "docker-image", "--name", "larica", image)...)

	remove := func() {
		pipe(t, "", "delete", "--ignore-not-found", "--cascade=foreground", "job/k6", "job/invariants",
			"configmap/k6-scripts", "secret/cluster-tests")
	}
	t.Cleanup(remove)
	pipe(t, "", "create", "configmap", "k6-scripts", "--from-literal=orders.js="+read(t, "test/load/orders.js"))
	pipe(t, "", "create", "secret", "generic", "cluster-tests",
		"--from-literal=BASE_URL=http://order:8080", "--from-literal=TRACKING_URL=http://realtime:8080",
		"--from-literal=RATE=2", "--from-literal=DURATION=20s",
		"--from-literal=KAFKA_BROKERS=larica-kafka-bootstrap:9092",
		"--from-literal=SINCE="+time.Now().UTC().Format(time.RFC3339))

	for _, step := range []struct{ name, manifest string }{
		{"k6", read(t, "deploy/cluster-tests/k6.yaml")},
		{"invariants", strings.ReplaceAll(read(t, "deploy/cluster-tests/invariants.yaml"), "IMAGE_TAG", "kind")},
	} {
		pipe(t, step.manifest, "apply", "-f", "-")
		// A job that failed never completes, so wait for either end.
		status := ""
		testenv.Eventually(t, 6*time.Minute, func() error {
			status = pipe(t, "", "get", "job/"+step.name, "--output", "jsonpath={.status.succeeded}/{.status.failed}")
			if status != "1/" && status != "/1" {
				return fmt.Errorf("%s did not end: %s", step.name, pipe(t, "", "get", "pods", "--selector", "job-name="+step.name))
			}
			return nil
		})
		logs := pipe(t, "", "logs", "job/"+step.name, "--tail", "60")
		if status != "1/" {
			t.Fatalf("%s failed:\n%s", step.name, logs)
		}
		t.Logf("%s:\n%s", step.name, logs)
	}
}
