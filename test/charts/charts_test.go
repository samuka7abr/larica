//go:build charts

// Package charts_test renders the Helm charts and checks what would reach the
// cluster. Run it with "make charts".
package charts_test

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const charts = "../../charts"

var services = []string{"order", "payment", "restaurant", "delivery", "notification", "realtime", "simulator"}

type manifest struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string
	Spec       struct {
		Selector                   yaml.Node
		MaxUnavailable             *int   `yaml:"maxUnavailable"`
		MinAvailable               *int   `yaml:"minAvailable"`
		UnhealthyPodEvictionPolicy string `yaml:"unhealthyPodEvictionPolicy"`
		Ports                      []struct {
			TargetPort string `yaml:"targetPort"`
		}
		Template struct {
			Metadata struct{ Labels map[string]string }
			Spec     pod
		}
		PodMetricsEndpoints []struct{ Port string } `yaml:"podMetricsEndpoints"`
	}
}

type pod struct {
	AutomountServiceAccountToken *bool `yaml:"automountServiceAccountToken"`
	SecurityContext              struct {
		RunAsNonRoot   bool                  `yaml:"runAsNonRoot"`
		SeccompProfile struct{ Type string } `yaml:"seccompProfile"`
	} `yaml:"securityContext"`
	Containers                []container
	TopologySpreadConstraints []spread `yaml:"topologySpreadConstraints"`
}

type spread struct {
	MaxSkew           int           `yaml:"maxSkew"`
	TopologyKey       string        `yaml:"topologyKey"`
	WhenUnsatisfiable string        `yaml:"whenUnsatisfiable"`
	LabelSelector     labelSelector `yaml:"labelSelector"`
	MatchLabelKeys    []string      `yaml:"matchLabelKeys"`
}

type labelSelector struct {
	MatchLabels map[string]string `yaml:"matchLabels"`
}

type container struct {
	Env             []variable
	LivenessProbe   probe `yaml:"livenessProbe"`
	ReadinessProbe  probe `yaml:"readinessProbe"`
	SecurityContext struct {
		AllowPrivilegeEscalation *bool `yaml:"allowPrivilegeEscalation"`
		ReadOnlyRootFilesystem   bool  `yaml:"readOnlyRootFilesystem"`
		Capabilities             struct{ Drop, Add []string }
	} `yaml:"securityContext"`
	Resources struct{ Requests, Limits map[string]string }
}

type variable struct {
	Name, Value string
	ValueFrom   struct {
		SecretKeyRef struct{ Name, Key string } `yaml:"secretKeyRef"`
	} `yaml:"valueFrom"`
}

type probe struct {
	HTTPGet struct{ Path, Port string } `yaml:"httpGet"`
}

// template runs "helm template" with the values that every service needs.
func template(t *testing.T, service string, args ...string) ([]manifest, error) {
	t.Helper()
	helm := strings.Fields(os.Getenv("HELM"))
	if len(helm) == 0 {
		t.Fatal("HELM is not set: run make charts")
	}
	command := slices.Concat(helm, []string{"template", service, filepath.Join(charts, service), "--values", "values.yaml"}, args)
	var stdout, stderr bytes.Buffer
	run := exec.CommandContext(t.Context(), command[0], command[1:]...)
	run.Stdout, run.Stderr = &stdout, &stderr
	if err := run.Run(); err != nil {
		return nil, errors.New(stderr.String())
	}
	var manifests []manifest
	for decoder := yaml.NewDecoder(&stdout); ; {
		var m manifest
		if err := decoder.Decode(&m); errors.Is(err, io.EOF) {
			return manifests, nil
		} else if err != nil {
			t.Fatal(err)
		}
		manifests = append(manifests, m)
	}
}

func render(t *testing.T, service string, args ...string) []manifest {
	t.Helper()
	manifests, err := template(t, service, args...)
	if err != nil {
		t.Fatal(err)
	}
	return manifests
}

func ofKind(manifests []manifest, kind string) (found []manifest) {
	for _, m := range manifests {
		if m.Kind == kind {
			found = append(found, m)
		}
	}
	return found
}

// deployed returns the pod of the only Deployment and its only container.
func deployed(t *testing.T, manifests []manifest) (pod, container) {
	t.Helper()
	deployments := ofKind(manifests, "Deployment")
	if len(deployments) != 1 || len(deployments[0].Spec.Template.Spec.Containers) != 1 {
		t.Fatalf("got %+v, want one Deployment with one container", deployments)
	}
	p := deployments[0].Spec.Template.Spec
	return p, p.Containers[0]
}

func forEachService(t *testing.T, test func(t *testing.T, service string)) {
	for _, service := range services {
		t.Run(service, func(t *testing.T) { test(t, service) })
	}
}

func TestSecretsAreOnlyReferences(t *testing.T) {
	// The secrets of each service, the first of which the test renames.
	secrets := map[string][]string{
		"order":        {"DATABASE_URL", "JWT_SECRET"},
		"payment":      {"DATABASE_URL"},
		"restaurant":   {"DATABASE_URL", "JWT_SECRET"},
		"notification": {"DATABASE_URL"},
		"delivery":     {"DATABASE_URL", "JWT_SECRET", "REDIS_URL"},
		"realtime":     {"JWT_SECRET", "REDIS_URL"},
		"simulator":    {"JWT_SECRET"},
	}
	forEachService(t, func(t *testing.T, service string) {
		renamed := secrets[service][0]
		manifests := render(t, service, "--set", "common.secrets."+renamed+".name=other", "--set", "common.secrets."+renamed+".key=url")
		if len(ofKind(manifests, "Secret")) != 0 {
			t.Error("the chart creates a Secret")
		}
		want := map[string][2]string{}
		for _, name := range secrets[service] {
			want[name] = [2]string{service, name}
		}
		want[renamed] = [2]string{"other", "url"}
		got := map[string][2]string{}
		_, c := deployed(t, manifests)
		for _, v := range c.Env {
			if ref := v.ValueFrom.SecretKeyRef; ref.Name != "" {
				got[v.Name] = [2]string{ref.Name, ref.Key}
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("got references %v, want %v", got, want)
		}
	})
}

func TestPodIsRestricted(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		p, c := deployed(t, render(t, service))
		if !p.SecurityContext.RunAsNonRoot || p.SecurityContext.SeccompProfile.Type != "RuntimeDefault" {
			t.Errorf("got pod security context %+v", p.SecurityContext)
		}
		if p.AutomountServiceAccountToken == nil || *p.AutomountServiceAccountToken {
			t.Error("the pod has a token of the Kubernetes API")
		}
		s := c.SecurityContext
		if !s.ReadOnlyRootFilesystem || s.AllowPrivilegeEscalation == nil || *s.AllowPrivilegeEscalation ||
			!slices.Equal(s.Capabilities.Drop, []string{"ALL"}) || len(s.Capabilities.Add) != 0 {
			t.Errorf("got container security context %+v", s)
		}
		for name, resources := range map[string]map[string]string{"requests": c.Resources.Requests, "limits": c.Resources.Limits} {
			if resources["cpu"] == "" || resources["memory"] == "" {
				t.Errorf("got %s %v", name, resources)
			}
		}
	})
}

func TestProbesUseTheMetricsPort(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		_, c := deployed(t, render(t, service))
		for path, p := range map[string]probe{"/healthz": c.LivenessProbe, "/readyz": c.ReadinessProbe} {
			if p.HTTPGet.Path != path || p.HTTPGet.Port != "metrics" {
				t.Errorf("got %+v, want %s", p, path)
			}
		}
		if !slices.ContainsFunc(c.Env, func(v variable) bool { return v.Name == "METRICS_ADDR" && v.Value == ":9100" }) {
			t.Errorf("METRICS_ADDR is not :9100 in %+v", c.Env)
		}
	})
}

// Only the APIs are reachable by name, and /metrics never is.
func TestNoServiceExposesTheMetrics(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		var exposed []string
		for _, s := range ofKind(render(t, service), "Service") {
			for _, port := range s.Spec.Ports {
				exposed = append(exposed, port.TargetPort)
			}
		}
		want := map[string][]string{
			"order": {"http"}, "realtime": {"http"}, "restaurant": {"http", "grpc"}, "delivery": {"grpc"},
		}[service]
		if !slices.Equal(exposed, want) {
			t.Errorf("got ports %v, want %v", exposed, want)
		}
	})
}

func TestPodMonitorIsOptIn(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		if found := ofKind(render(t, service), "PodMonitor"); len(found) != 0 {
			t.Error("there is a PodMonitor by default, and the cluster may not know this kind")
		}
		found := ofKind(render(t, service, "--set", "common.podMonitor.enabled=true"), "PodMonitor")
		if len(found) != 1 || len(found[0].Spec.PodMetricsEndpoints) != 1 || found[0].Spec.PodMetricsEndpoints[0].Port != "metrics" {
			t.Errorf("got %+v", found)
		}
	})
}

// ownPods is the only selector that matches the pods of one service of one
// release and no other. The release has the name of the service here.
func ownPods(service string) map[string]string {
	return map[string]string{"app.kubernetes.io/name": service, "app.kubernetes.io/instance": service}
}

// A budget for a single replica would block the drain of its node.
func TestNoDisruptionBudgetForOneReplica(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		for _, replicas := range []string{"0", "1"} {
			if found := ofKind(render(t, service, "--set", "common.replicas="+replicas), "PodDisruptionBudget"); len(found) != 0 {
				t.Errorf("got a budget with %s replicas: %+v", replicas, found)
			}
		}
	})
}

// With more replicas, a drain takes one pod at a time, and a pod that is not
// ready never holds it.
func TestDisruptionBudgetForTwoReplicasOrMore(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		for _, replicas := range []string{"2", "3"} {
			found := ofKind(render(t, service, "--set", "common.replicas="+replicas), "PodDisruptionBudget")
			if len(found) != 1 {
				t.Fatalf("got %d budgets with %s replicas, want one", len(found), replicas)
			}
			budget := found[0]
			if budget.APIVersion != "policy/v1" || budget.Spec.MaxUnavailable == nil || *budget.Spec.MaxUnavailable != 1 ||
				budget.Spec.MinAvailable != nil || budget.Spec.UnhealthyPodEvictionPolicy != "AlwaysAllow" {
				t.Errorf("got %+v", budget)
			}
			var selector labelSelector
			if err := budget.Spec.Selector.Decode(&selector); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(selector.MatchLabels, ownPods(service)) {
				t.Errorf("got selector %v, want %v", selector.MatchLabels, ownPods(service))
			}
		}
	})
}

// The spread is only a preference, so a cluster of one node still starts every
// replica. Each revision is spread by itself, so a rollout ends up spread too.
func TestReplicasAreSpreadByNodeAndZone(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		for _, replicas := range []string{"1", "2"} {
			manifests := render(t, service, "--set", "common.replicas="+replicas)
			p, _ := deployed(t, manifests)
			var keys []string
			for _, c := range p.TopologySpreadConstraints {
				keys = append(keys, c.TopologyKey)
				if c.MaxSkew != 1 || c.WhenUnsatisfiable != "ScheduleAnyway" ||
					!slices.Equal(c.MatchLabelKeys, []string{"pod-template-hash"}) ||
					!maps.Equal(c.LabelSelector.MatchLabels, ownPods(service)) {
					t.Errorf("got %+v with %s replicas", c, replicas)
				}
			}
			if want := []string{"kubernetes.io/hostname", "topology.kubernetes.io/zone"}; !slices.Equal(keys, want) {
				t.Errorf("got keys %v with %s replicas, want %v", keys, replicas, want)
			}
			labels := ofKind(manifests, "Deployment")[0].Spec.Template.Metadata.Labels
			for name, value := range ownPods(service) {
				if labels[name] != value {
					t.Errorf("the selectors do not match the pod labels %v", labels)
				}
			}
		}
	})
}

// Compose and the charts configure the same binaries, so a new variable must
// be in both.
func TestSameVariablesAsCompose(t *testing.T) {
	content, err := os.ReadFile("../../compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct{ Environment map[string]string }
	}
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatal(err)
	}
	forEachService(t, func(t *testing.T, service string) {
		var args []string
		if service != "simulator" { // it does not send traces in compose
			args = []string{"--set", "common.tracing.endpoint=http://tempo:4318"}
		}
		_, c := deployed(t, render(t, service, args...))
		var got []string
		for _, v := range c.Env {
			got = append(got, v.Name)
		}
		slices.Sort(got)
		if want := slices.Sorted(maps.Keys(compose.Services[service].Environment)); !slices.Equal(got, want) {
			t.Errorf("got  %v\nwant %v", got, want)
		}
	})
}

// Everything the services share lives in the library chart.
func TestServiceChartsOnlyIncludeTheLibrary(t *testing.T) {
	forEachService(t, func(t *testing.T, service string) {
		files, err := filepath.Glob(filepath.Join(charts, service, "templates", "*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 {
			t.Fatalf("got templates %v, want only one", files)
		}
		content, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(content)); got != `{{- include "common.service" . }}` {
			t.Errorf("got template %s", got)
		}
	})
}

func TestInvalidValuesAreRefused(t *testing.T) {
	for name, tt := range map[string]struct{ set, want string }{
		"typo in a value":          {"common.replica=2", "'replica'"},
		"typo outside of common":   {"comon.replicas=2", "'comon'"},
		"typo in a setting":        {"common.env.PAYMENT_DECLNE_RATE=1", "PAYMENT_DECLNE_RATE"},
		"secret as a plain value":  {"common.env.DATABASE_URL=postgres://localhost", "DATABASE_URL"},
		"value in place of a name": {"common.secrets.DATABASE_URL.value=postgres://localhost", "'value'"},
		"no tag":                   {"common.image.tag=", "/image/tag"},
		"tag that moves":           {"common.image.tag=latest", "/image/tag"},
		"no broker":                {"common.kafka.brokers=", "/kafka/brokers"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := template(t, "payment", "--set", tt.set)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got error %v, want one about %q", err, tt.want)
			}
		})
	}
}
