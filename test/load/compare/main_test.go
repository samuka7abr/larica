package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyAClearlySlowerChangeFails(t *testing.T) {
	for _, tt := range []struct {
		name       string
		base, head []float64
		slower     bool
	}{
		{"the same", []float64{40}, []float64{40}, false},
		{"faster", []float64{40}, []float64{20}, false},
		{"noise on a fast path", []float64{5}, []float64{19}, false},
		{"above the margin of a fast path", []float64{5}, []float64{21}, true},
		{"noise on a slow path", []float64{100}, []float64{149}, false},
		{"above the factor of a slow path", []float64{100}, []float64{151}, true},
		{"one bad run of two", []float64{40, 90}, []float64{200, 41}, false},
		{"both runs slow", []float64{40, 90}, []float64{200, 180}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "base", tt.base)
			write(t, dir, "head", tt.head)
			err := run([]string{dir}, io.Discard)
			if errors.Is(err, errSlower) != tt.slower || (!tt.slower && err != nil) {
				t.Errorf("got %v, want slower = %v", err, tt.slower)
			}
		})
	}
}

func TestAMissingMeasurementFails(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "base", []float64{40})
	if err := run([]string{dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "no summary of head") {
		t.Errorf("got %v", err)
	}
	write(t, dir, "head", []float64{0})
	if err := run([]string{dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "no latency") {
		t.Errorf("got %v", err)
	}
}

func write(t *testing.T, dir, side string, p95 []float64) {
	t.Helper()
	for i, value := range p95 {
		content := fmt.Sprintf(`{"metrics":{"http_req_duration{name:create}":{"p(95)":%v}}}`, value)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s-%d.json", side, i)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
