//go:build kind && gitops

package e2e_test

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const ownImages = "ghcr.io/samuka7abr/larica-"

// git runs in a directory, as nobody in particular.
func git(t *testing.T, dir string, arguments ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", arguments...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@example.com")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", arguments, err, output)
	}
	return strings.TrimSpace(string(output))
}

// serveGit serves the repositories of a directory by HTTP until the end of the
// test, and returns the address of the directory as the cluster reaches it.
func serveGit(t *testing.T, directory string) string {
	t.Helper()
	backend, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// The address of this machine in the network of the node.
	var host string
	for _, address := range strings.Fields(run(t, "docker", "network", "inspect", "kind",
		"--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}")) {
		if ip := net.ParseIP(address); ip.To4() != nil {
			host = address
		}
	}
	if host == "" {
		t.Fatal("the network of kind has no IPv4 gateway")
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: &cgi.Handler{
			Path: backend, Args: []string{"http-backend"},
			Env: []string{"GIT_PROJECT_ROOT=" + directory, "GIT_HTTP_EXPORT_ALL=1"},
		},
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + net.JoinHostPort(host, port)
}

// followRepository points the root application, and so all that it creates, at another
// repository.
func followRepository(t *testing.T, repository string) {
	t.Helper()
	patch, err := json.Marshal(map[string]any{"spec": map[string]any{"source": map[string]any{
		"repoURL":        repository,
		"targetRevision": "main",
		"helm":           map[string]any{"valuesObject": map[string]any{"repoURL": repository, "revision": "main"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	kubectl(t, "patch", "application", "larica", "--namespace", "argocd", "--type", "merge", "--patch", string(patch))
}

type deployment struct {
	Metadata struct{ Name string }
	Spec     struct {
		Replicas int
		Template struct {
			Spec struct{ Containers []struct{ Image string } }
		}
	}
	Status struct{ Replicas, UpdatedReplicas, ReadyReplicas int }
}

// services returns the deployments that run an image of this repository.
func services(t *testing.T) []deployment {
	t.Helper()
	var list struct{ Items []deployment }
	output := kubectl(t, "get", "deployments", "--namespace", "larica", "--output", "json")
	if err := json.Unmarshal([]byte(output), &list); err != nil {
		t.Fatal(err)
	}
	var found []deployment
	for _, d := range list.Items {
		if strings.HasPrefix(d.Spec.Template.Spec.Containers[0].Image, ownImages) {
			found = append(found, d)
		}
	}
	if len(found) == 0 {
		t.Fatal("no service runs in the cluster")
	}
	return found
}

// publish stands for the images that CI publishes for a commit: the ones that
// run, under the tag of the new commit, already in the node.
func publish(t *testing.T, sha string) {
	t.Helper()
	for _, d := range services(t) {
		image := d.Spec.Template.Spec.Containers[0].Image
		repository, _, _ := strings.Cut(image, ":")
		run(t, "docker", "exec", node, "ctr", "--namespace", "k8s.io", "images", "tag", image, repository+":"+sha)
	}
}

// A merge on main reaches the cluster by Git alone: CI publishes the images and
// writes their tag with scripts/release.sh, and Argo CD does the rest. The
// cluster follows a copy of this repository, so that the test can merge into it.
func TestGitOpsRunsWhatIsMergedOnMain(t *testing.T) {
	directory := t.TempDir()
	origin, clone := filepath.Join(directory, "larica.git"), filepath.Join(directory, "clone")
	git(t, directory, "init", "--quiet", "--bare", "--initial-branch", "main", origin)
	git(t, origin, "config", "receive.shallowUpdate", "true") // a checkout may be shallow
	git(t, "../..", "push", "--quiet", origin, "HEAD:refs/heads/main")
	followRepository(t, serveGit(t, directory)+"/larica.git")

	git(t, directory, "clone", "--quiet", origin, clone)
	git(t, clone, "commit", "--quiet", "--allow-empty", "--message", "a merge")
	git(t, clone, "push", "--quiet", "origin", "HEAD:main")
	merged := git(t, clone, "rev-parse", "HEAD")
	publish(t, merged)
	release := exec.CommandContext(t.Context(), "./scripts/release.sh", merged)
	release.Dir = clone
	if output, err := release.CombinedOutput(); err != nil {
		t.Fatalf("release: %v\n%s", err, output)
	}

	testenv.Eventually(t, 5*time.Minute, func() error {
		for _, d := range services(t) {
			image, want := d.Spec.Template.Spec.Containers[0].Image, d.Spec.Replicas
			if !strings.HasSuffix(image, ":"+merged) {
				return fmt.Errorf("%s still runs %s", d.Metadata.Name, image)
			}
			if s := d.Status; s.Replicas != want || s.UpdatedReplicas != want || s.ReadyReplicas != want {
				return fmt.Errorf("%s is rolling out: %+v of %d", d.Metadata.Name, s, want)
			}
		}
		return nil
	})
}
