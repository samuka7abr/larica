//go:build charts

package charts_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"
)

type job struct {
	Kind string
	Spec struct {
		BackoffLimit *int `yaml:"backoffLimit"`
		Template     struct {
			Spec struct {
				RestartPolicy string `yaml:"restartPolicy"`
				Containers    []struct {
					Env []struct {
						Name      string
						Value     string
						ValueFrom struct {
							SecretKeyRef struct{ Name, Key string } `yaml:"secretKeyRef"`
						} `yaml:"valueFrom"`
					}
				}
			}
		}
	}
}

// Nothing of an environment is written in the jobs: they run unchanged in kind
// and in the cluster.
func TestClusterTestJobsReadTheirAddressesFromSecrets(t *testing.T) {
	want := map[string][]string{
		"k6.yaml":         {"BASE_URL", "TRACKING_URL", "JWT_SECRET", "RATE", "DURATION"},
		"invariants.yaml": {"ORDER_DATABASE_URL", "PAYMENT_DATABASE_URL", "KAFKA_BROKERS", "SINCE"},
	}
	for file, names := range want {
		content, err := os.ReadFile(filepath.Join("../../deploy/cluster-tests", file))
		if err != nil {
			t.Fatal(err)
		}
		var j job
		if err := yaml.Unmarshal(content, &j); err != nil {
			t.Fatal(err)
		}
		// A test that ran twice would not be the one that was measured.
		if j.Kind != "Job" || j.Spec.BackoffLimit == nil || *j.Spec.BackoffLimit != 0 || j.Spec.Template.Spec.RestartPolicy != "Never" {
			t.Errorf("%s: want a Job that never retries", file)
		}
		var got []string
		for _, env := range j.Spec.Template.Spec.Containers[0].Env {
			if env.Name == "K6_NO_USAGE_REPORT" {
				continue
			}
			got = append(got, env.Name)
			if env.Value != "" || env.ValueFrom.SecretKeyRef.Name == "" || env.ValueFrom.SecretKeyRef.Key == "" {
				t.Errorf("%s: %s does not come from a Secret", file, env.Name)
			}
		}
		slices.Sort(got)
		slices.Sort(names)
		if !slices.Equal(got, names) {
			t.Errorf("%s: got the variables %v, want %v", file, got, names)
		}
	}
}
