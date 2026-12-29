//go:build charts

package charts_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const root = "../.."

var (
	// A variable read by the code: service.Env("X"), EnvOr("X", ...), os.Getenv("X").
	variableRead = regexp.MustCompile(`(?:Env|EnvOr|Getenv|LookupEnv)\(\s*"([A-Z][A-Z0-9_]*)"`)
	// A topic named by the code: const ordersTopic = "orders".
	topicName = regexp.MustCompile(`\w*[tT]opic\s*=\s*"([^"]+)"`)
)

// Commands that run only on the machine of a developer or in a test, never in
// the cluster.
var localCommands = map[string]bool{"invariants": true, "routes": true, "token": true}

// docs/PLATAFORMA.md is all that whoever builds the cluster reads, so whatever
// the code and the charts use has to be named there, as `name`.
func TestPlatformDocumentNamesEverything(t *testing.T) {
	document := read(t, "docs/PLATAFORMA.md")
	for kind, names := range map[string][]string{
		"service or image": deployedServices(t),
		"variable":         variables(t),
		"secret or key":    secretReferences(t),
		"topic":            topics(t),
	} {
		if len(names) == 0 {
			t.Errorf("found no %s: the test is looking in the wrong place", kind)
		}
		for _, name := range names {
			if !strings.Contains(document, "`"+name+"`") {
				t.Errorf("docs/PLATAFORMA.md does not mention the %s `%s`", kind, name)
			}
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// deployedServices returns what has a chart or a command, and its image.
func deployedServices(t *testing.T) []string {
	t.Helper()
	found := map[string]bool{}
	for _, pattern := range []string{"charts/*", "cmd/*"} {
		paths, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if name := filepath.Base(path); name != "common" && !localCommands[name] {
				found[name] = true
			}
		}
	}
	for _, service := range services {
		var values struct {
			Common struct{ Image struct{ Repository string } }
		}
		if err := yaml.Unmarshal([]byte(read(t, "charts/"+service+"/values.yaml")), &values); err != nil {
			t.Fatal(err)
		}
		found[values.Common.Image.Repository] = true
	}
	return slices.Sorted(maps.Keys(found))
}

// sources returns the code of the services, without tests and test helpers.
func sources(t *testing.T) []string {
	t.Helper()
	var contents []string
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case entry.IsDir() && (entry.Name() == "testenv" || dir == "cmd" && localCommands[entry.Name()]):
				return fs.SkipDir
			case entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
				return nil
			}
			content, err := os.ReadFile(path)
			contents = append(contents, string(content))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return contents
}

func matches(t *testing.T, pattern *regexp.Regexp) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	for _, content := range sources(t) {
		for _, match := range pattern.FindAllStringSubmatch(content, -1) {
			found[match[1]] = true
		}
	}
	return found
}

// containers returns the container of every service, with all that is optional
// turned on.
func containers(t *testing.T) []container {
	t.Helper()
	var found []container
	for _, service := range services {
		_, c := deployed(t, render(t, service, "--set", "common.tracing.endpoint=http://collector:4318"))
		found = append(found, c)
	}
	return found
}

func variables(t *testing.T) []string {
	t.Helper()
	found := matches(t, variableRead)
	for _, c := range containers(t) {
		for _, v := range c.Env {
			found[v.Name] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

func secretReferences(t *testing.T) []string {
	t.Helper()
	found := map[string]bool{}
	for _, c := range containers(t) {
		for _, v := range c.Env {
			if ref := v.ValueFrom.SecretKeyRef; ref.Name != "" {
				found[ref.Name], found[ref.Key] = true, true
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// topics returns those named by the code and those that the local setup
// creates, which include the dead letter topics.
func topics(t *testing.T) []string {
	t.Helper()
	found := matches(t, topicName)
	var compose struct {
		Services map[string]struct{ Environment map[string]string }
	}
	if err := yaml.Unmarshal([]byte(read(t, "compose.yaml")), &compose); err != nil {
		t.Fatal(err)
	}
	created := compose.Services["kafka-init"].Environment["TOPICS"]
	// Where the list lives once the cluster manifests share it with compose.
	if content, err := os.ReadFile(filepath.Join(root, "deploy/kafka/topics.txt")); err == nil {
		created = string(content)
	}
	if created == "" {
		t.Fatal("found no list of the topics to create")
	}
	for _, topic := range strings.Fields(created) {
		found[topic] = true
	}
	return slices.Sorted(maps.Keys(found))
}
