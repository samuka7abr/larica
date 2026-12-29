package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Without being able to look, the command never says that everything holds.
func TestExitsWithTwoWhenItCannotCheck(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "accepted")
	if err := os.WriteFile(bad, []byte("not-an-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nothingThere := map[string]string{
		"ORDER_DATABASE_URL":   "postgres://nobody@127.0.0.1:1/order",
		"PAYMENT_DATABASE_URL": "postgres://nobody@127.0.0.1:1/payment",
		"KAFKA_BROKERS":        "127.0.0.1:1",
	}
	since := []string{"-since", "2026-01-01T00:00:00Z"}
	for name, test := range map[string]struct {
		arguments   []string
		environment map[string]string
		message     string
	}{
		"no start":      {nil, nothingThere, "-since"},
		"bad list":      {append([]string{"-accepted", bad}, since...), nothingThere, "-accepted"},
		"no addresses":  {since, nil, "ORDER_DATABASE_URL is not set"},
		"database down": {since, nothingThere, "read order database"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), test.arguments, func(key string) string { return test.environment[key] }, &stdout, &stderr)
			if code != exitUnknown || stdout.Len() != 0 || !strings.Contains(stderr.String(), test.message) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
			}
		})
	}
}
