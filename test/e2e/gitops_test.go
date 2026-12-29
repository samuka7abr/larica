//go:build kind && gitops

package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func replicas(t *testing.T, service string) string {
	t.Helper()
	return kubectl(t, "get", "deployment", service, "--namespace", "larica",
		"--ignore-not-found", "--output", "jsonpath={.spec.replicas}/{.status.readyReplicas}")
}

func TestGitOpsUndoesManualChanges(t *testing.T) {
	for name, change := range map[string][]string{
		"scaled":  {"scale", "deployment", "payment", "--replicas", "3"},
		"deleted": {"delete", "deployment", "restaurant"},
	} {
		t.Run(name, func(t *testing.T) {
			kubectl(t, append(change, "--namespace", "larica")...)
			testenv.Eventually(t, patience, func() error {
				if got := replicas(t, change[2]); got != "1/1" {
					return fmt.Errorf("%s has %q replicas, want the 1 of Git", change[2], got)
				}
				return nil
			})
		})
	}
}

// The PodMonitor of each chart is enough for Prometheus to find the pods.
func TestGitOpsPrometheusReadsTheServices(t *testing.T) {
	query := "/api/v1/namespaces/monitoring/services/monitoring-kube-prometheus-prometheus:9090/proxy/api/v1/query?query=" +
		url.QueryEscape(`count(count by (job) (up{namespace="larica"} == 1))`)
	testenv.Eventually(t, patience, func() error {
		var reply struct {
			Data struct{ Result []struct{ Value []any } }
		}
		if err := json.Unmarshal([]byte(kubectl(t, "get", "--raw", query)), &reply); err != nil {
			return err
		}
		if len(reply.Data.Result) != 1 || reply.Data.Result[0].Value[1] != "6" {
			return fmt.Errorf("services with a target up: %v, want 6", reply.Data.Result)
		}
		return nil
	})
}
