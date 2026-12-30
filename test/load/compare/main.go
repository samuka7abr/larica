// Command compare reads the k6 summaries of the same load on the base branch and
// on a change, and fails if the change creates orders more slowly. Each side may
// have several measurements, and its best one counts, which leaves out most of
// the noise of a shared machine. See "make load-compare".
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// The change fails only when its p95 is above both limits: the factor catches a
// slower path, and the margin keeps a few milliseconds of noise on a fast one
// from failing it.
const (
	factor = 1.5
	margin = 15.0 // milliseconds
)

var errSlower = errors.New("creating an order got slower")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run takes the directory with the summaries, named base-*.json and
// head-*.json.
func run(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: compare <directory of the summaries>")
	}
	base, err := best(args[0], "base")
	if err != nil {
		return err
	}
	head, err := best(args[0], "head")
	if err != nil {
		return err
	}
	limit := max(base*factor, base+margin)
	if _, err := fmt.Fprintf(out, "| POST /orders, p95 | ms |\n| --- | --- |\n| base | %.1f |\n| this change | %.1f |\n| limit | %.1f |\n",
		base, head, limit); err != nil {
		return err
	}
	if head > limit {
		return fmt.Errorf("%w: p95 went from %.1f ms to %.1f ms", errSlower, base, head)
	}
	return nil
}

// best returns the lowest p95 of the creation of orders of one side.
func best(dir, side string) (float64, error) {
	paths, err := filepath.Glob(filepath.Join(dir, side+"-*.json"))
	if err != nil {
		return 0, err
	}
	if len(paths) == 0 {
		return 0, fmt.Errorf("no summary of %s in %s", side, dir)
	}
	lowest := math.Inf(1)
	for _, path := range paths {
		content, err := os.ReadFile(path) //nolint:gosec // written by k6
		if err != nil {
			return 0, err
		}
		var summary struct {
			Metrics map[string]struct {
				P95 float64 `json:"p(95)"`
			} `json:"metrics"`
		}
		if err := json.Unmarshal(content, &summary); err != nil {
			return 0, fmt.Errorf("%s: %w", path, err)
		}
		// A run in which no order was created has nothing to compare.
		create := summary.Metrics["http_req_duration{name:create}"]
		if create.P95 <= 0 {
			return 0, fmt.Errorf("%s has no latency of the creation of orders", path)
		}
		lowest = min(lowest, create.P95)
	}
	return lowest, nil
}
