package testenv_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEnvScriptAddsTheRedisPassword(t *testing.T) {
	const existing = "JWT_SECRET=already-there\n" // written before Redis existed
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		t.Helper()
		if output, err := exec.CommandContext(t.Context(), "../../../scripts/env.sh", file).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}

	first := run()
	if !strings.HasPrefix(first, existing) || strings.Count(first, "JWT_SECRET=") != 1 {
		t.Error("an existing value has changed")
	}
	if !regexp.MustCompile(`(?m)^REDIS_PASSWORD=[0-9a-f]{48}$`).MatchString(first) {
		t.Error("no REDIS_PASSWORD")
	}
	if run() != first {
		t.Error("the second run changed the file")
	}
}
