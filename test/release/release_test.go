// Package release_test runs the script that CI uses to hand a new version to
// GitOps, against a repository on disk.
package release_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	values = "deploy/environments/image.yaml"
	author = "Samuel Abrão <163413922+samuka7abr@users.noreply.github.com>"
)

type repository struct {
	t              *testing.T
	remote, runner string
}

func git(t *testing.T, directory string, arguments ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", arguments...)
	command.Dir = directory
	command.Env = environment()
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", arguments, err, output)
	}
	return strings.TrimSpace(string(output))
}

// environment keeps the configuration of this machine out of the test.
func environment() []string {
	return append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=someone", "GIT_AUTHOR_EMAIL=someone@example.com",
		"GIT_COMMITTER_NAME=someone", "GIT_COMMITTER_EMAIL=someone@example.com")
}

// newRepository has a remote with an empty values file and a clone of it, as
// the runner of CI would have.
func newRepository(t *testing.T) repository {
	t.Helper()
	r := repository{t: t, remote: t.TempDir(), runner: t.TempDir()}
	git(t, r.remote, "init", "--quiet", "--bare", "--initial-branch", "main")
	git(t, r.runner, "clone", "--quiet", r.remote, ".")
	r.write(values, "common:\n  image:\n    tag: \"\"\n")
	r.merge("first")
	return r
}

func (r repository) write(file, content string) {
	r.t.Helper()
	path := filepath.Join(r.runner, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// merge adds a commit to main and returns its SHA.
func (r repository) merge(message string) string {
	r.t.Helper()
	git(r.t, r.runner, "checkout", "--quiet", "-B", "main")
	git(r.t, r.runner, "add", "--all")
	git(r.t, r.runner, "commit", "--quiet", "--allow-empty", "--message", message)
	git(r.t, r.runner, "push", "--quiet", "origin", "main")
	return git(r.t, r.runner, "rev-parse", "HEAD")
}

func (r repository) release(sha string) {
	r.t.Helper()
	script, err := filepath.Abs("../../scripts/release.sh")
	if err != nil {
		r.t.Fatal(err)
	}
	command := exec.CommandContext(r.t.Context(), script, sha)
	command.Dir = r.runner
	command.Env = environment()
	if output, err := command.CombinedOutput(); err != nil {
		r.t.Fatalf("release %s: %v\n%s", sha, err, output)
	}
}

func (r repository) main(arguments ...string) string {
	r.t.Helper()
	return git(r.t, r.remote, arguments...)
}

func (r repository) expectTag(sha string) {
	r.t.Helper()
	if content := r.main("show", "main:"+values); !strings.HasSuffix(content, "tag: "+sha) {
		r.t.Errorf("main has\n%s\nwant the tag %s", content, sha)
	}
}

func TestWritesTheTagAsTheAuthor(t *testing.T) {
	r := newRepository(t)
	sha := r.merge("feature")
	r.release(sha)

	r.expectTag(sha)
	if got := r.main("log", "-1", "--format=%an <%ae>|%cn <%ce>", "main"); got != author+"|"+author {
		t.Errorf("author and committer = %s, want %s for both", got, author)
	}
	if got := r.main("log", "-1", "--format=%B", "main"); got != "chore(deploy): run "+sha[:12] {
		t.Errorf("message = %q", got)
	}
	if got := r.main("diff", "--name-only", "main~1", "main"); got != values {
		t.Errorf("changed %q, want only %s", got, values)
	}
}

func TestKeepsWhatWasMergedMeanwhile(t *testing.T) {
	r := newRepository(t)
	sha := r.merge("feature")
	r.write("other.txt", "merged while the images were built\n")
	r.merge("another feature")
	r.release(sha)

	r.expectTag(sha)
	r.main("cat-file", "-e", "main:other.txt")
}

func TestLateRunDoesNotBringBackAnOlderVersion(t *testing.T) {
	r := newRepository(t)
	older := r.merge("feature")
	newer := r.merge("another feature")
	r.release(newer)
	head := r.main("rev-parse", "main")

	r.release(older)
	r.release(newer) // a run that is repeated changes nothing either

	r.expectTag(newer)
	if got := r.main("rev-parse", "main"); got != head {
		t.Errorf("main moved from %s to %s", head, got)
	}
}

func TestPushesAgainWhenMainMoves(t *testing.T) {
	r := newRepository(t)
	sha := r.merge("feature")
	// Refuses the first push only, as when something is merged between the
	// fetch and the push.
	hook := "#!/bin/sh\n[ -e refused ] && exit 0\ntouch refused\nexit 1\n"
	if err := os.WriteFile(filepath.Join(r.remote, "hooks/pre-receive"), []byte(hook), 0o700); err != nil { //nolint:gosec // a hook has to be executable
		t.Fatal(err)
	}
	r.release(sha)

	r.expectTag(sha)
}
