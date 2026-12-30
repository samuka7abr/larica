package api_test

import (
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/samuka7abr/larica/api"
)

// A route as the services register it, such as "GET /orders/{id}".
var route = regexp.MustCompile(`Handle(?:Func)?\("((?:GET|POST|PUT|PATCH|DELETE) /[^"]*)"`)

// internal are the routes that are not part of the APIs: the probes, the
// metrics and the files of the tracking page.
var internal = []string{"GET /healthz", "GET /readyz", "GET /metrics", "GET /tracking/"}

// The contract has every route that the services register, and nothing else.
func TestTheContractHasEveryRoute(t *testing.T) {
	var served []string
	source := os.DirFS("../internal")
	err := fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		code, err := fs.ReadFile(source, path)
		for _, match := range route.FindAllSubmatch(code, -1) {
			if found := string(match[1]); !slices.Contains(internal, found) {
				served = append(served, found)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(api.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	var described []string
	for path, operations := range spec.Paths {
		for method := range operations {
			described = append(described, strings.ToUpper(method)+" "+path)
		}
	}

	slices.Sort(served)
	slices.Sort(described)
	if !slices.Equal(served, described) {
		t.Errorf("the services serve\n%s\nand openapi.yaml has\n%s", strings.Join(served, "\n"), strings.Join(described, "\n"))
	}
}
