//go:build charts

package charts_test

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var environments = []string{"kind", "eks"}

// A chart whose image CI has not published yet: Argo CD gets it in a later
// change, once the tag in image.yaml has that image.
var unpublished = []string{"notification"}

func installed() []string {
	return slices.DeleteFunc(slices.Clone(services), func(s string) bool { return slices.Contains(unpublished, s) })
}

type application struct {
	Metadata struct{ Name string }
	Spec     struct {
		Source struct {
			Chart, Path    string
			RepoURL        string `yaml:"repoURL"`
			TargetRevision string `yaml:"targetRevision"`
			Helm           struct {
				ValueFiles []string `yaml:"valueFiles"`
			}
			Directory struct{ Include string }
		}
		SyncPolicy struct {
			Automated struct {
				Prune    bool
				SelfHeal bool `yaml:"selfHeal"`
			}
		} `yaml:"syncPolicy"`
	}
}

// documents renders a chart of the repository and returns its manifests.
func documents[T any](t *testing.T, chart string, args ...string) []T {
	t.Helper()
	helm := strings.Fields(os.Getenv("HELM"))
	command := slices.Concat(helm, []string{"template", "release", filepath.Join(root, chart)}, args)
	var stdout, stderr bytes.Buffer
	run := exec.CommandContext(t.Context(), command[0], command[1:]...)
	run.Stdout, run.Stderr = &stdout, &stderr
	if err := run.Run(); err != nil {
		t.Fatal(stderr.String())
	}
	var found []T
	for decoder := yaml.NewDecoder(&stdout); ; {
		var document T
		if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
			return found
		} else if err != nil {
			t.Fatal(err)
		}
		found = append(found, document)
	}
}

func applications(t *testing.T, environment string) map[string]application {
	t.Helper()
	found := map[string]application{}
	for _, a := range documents[application](t, "deploy/argocd",
		"--values", filepath.Join(root, "deploy/environments", environment, "gitops.yaml")) {
		found[a.Metadata.Name] = a
	}
	return found
}

// Postgres and Redis are only for disposable clusters, and only a real
// environment has a secret manager to read from.
func TestEveryEnvironmentHasThePlatformAndTheServices(t *testing.T) {
	common := []string{"dashboards", "envoy-gateway", "external-secrets", "gateway", "kafka", "monitoring", "strimzi", "tempo"}
	common = append(common, installed()...)
	for environment, own := range map[string][]string{"kind": {"postgres", "redis"}, "eks": {"secrets"}} {
		got := slices.Sorted(maps.Keys(applications(t, environment)))
		want := slices.Sorted(slices.Values(append(slices.Clone(common), own...)))
		if !slices.Equal(got, want) {
			t.Errorf("%s has %v, want %v", environment, got, want)
		}
	}
}

func TestApplicationsUndoManualChanges(t *testing.T) {
	for _, environment := range environments {
		for name, a := range applications(t, environment) {
			if !a.Spec.SyncPolicy.Automated.SelfHeal || !a.Spec.SyncPolicy.Automated.Prune {
				t.Errorf("%s/%s does not sync, prune and heal by itself", environment, name)
			}
		}
	}
}

// What comes from outside has an exact version, and what is in the repository
// exists, with the files of values that it names.
func TestApplicationSourcesAreExact(t *testing.T) {
	exact := regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
	for _, environment := range environments {
		for name, a := range applications(t, environment) {
			source := a.Spec.Source
			if source.Chart != "" || strings.HasPrefix(source.RepoURL, "oci://") {
				if !exact.MatchString(source.TargetRevision) {
					t.Errorf("%s/%s: version %q is not exact", environment, name, source.TargetRevision)
				}
				continue
			}
			needed := append([]string{"Chart.yaml"}, source.Helm.ValueFiles...)
			if source.Directory.Include != "" {
				needed = []string{source.Directory.Include}
			}
			for _, file := range needed {
				if _, err := os.Stat(filepath.Join(root, source.Path, file)); err != nil {
					t.Errorf("%s/%s: %v", environment, name, err)
				}
			}
		}
	}
}

// The services run the version that CI wrote, whatever else the environment
// sets for them.
func TestServicesTakeTheTagFromGit(t *testing.T) {
	const tag = "../../deploy/environments/image.yaml"
	for _, environment := range environments {
		found := applications(t, environment)
		for _, service := range installed() {
			want := []string{tag}
			own := "deploy/environments/" + environment + "/" + service + ".yaml"
			if _, err := os.Stat(filepath.Join(root, own)); err == nil {
				want = append(want, "../../"+own)
			}
			if got := found[service].Spec.Source.Helm.ValueFiles; !slices.Equal(got, want) {
				t.Errorf("%s/%s reads %v, want %v", environment, service, got, want)
			}
		}
	}
}

// Every Secret that a chart refers to is made from the secret manager.
func TestExternalSecretsMakeEverySecretOfTheServices(t *testing.T) {
	type externalSecret struct {
		Metadata struct{ Name string }
		Spec     struct {
			Data []struct {
				SecretKey string `yaml:"secretKey"`
			}
		}
	}
	made := map[string]bool{}
	for _, secret := range documents[externalSecret](t, "deploy/secrets") {
		for _, data := range secret.Spec.Data {
			made[secret.Metadata.Name+"/"+data.SecretKey] = true
		}
	}
	for _, service := range services {
		_, c := deployed(t, render(t, service))
		for _, variable := range c.Env {
			ref := variable.ValueFrom.SecretKeyRef
			if ref.Name != "" && !made[ref.Name+"/"+ref.Key] {
				t.Errorf("nothing makes the key %s of the Secret %s", ref.Key, ref.Name)
			}
		}
	}
	for _, name := range []string{"grafana-admin/admin-user", "grafana-admin/admin-password"} {
		if !made[name] {
			t.Errorf("nothing makes %s", name)
		}
	}
}

func TestEveryDashboardIsLoaded(t *testing.T) {
	type configMap struct {
		Metadata struct{ Labels map[string]string }
		Data     map[string]string
	}
	var loaded []string
	for _, m := range documents[configMap](t, "deploy/dashboards") {
		if m.Metadata.Labels["grafana_dashboard"] != "1" {
			t.Errorf("Grafana does not look at a ConfigMap with labels %v", m.Metadata.Labels)
		}
		loaded = slices.AppendSeq(loaded, maps.Keys(m.Data))
	}
	files, err := filepath.Glob(filepath.Join(root, "deploy/dashboards/*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !slices.Contains(loaded, filepath.Base(file)) {
			t.Errorf("%s is in no ConfigMap", filepath.Base(file))
		}
	}
}
