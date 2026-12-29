package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samuka7abr/larica/test/load/report"
)

// summary is what k6 writes with --summary-export.
const summary = `{"metrics":{
	"http_req_duration{name:create}":{"p(95)":42.5},
	"http_req_failed":{"value":0.002},
	"orders_delivered":{"count":1790},
	"orders_unfinished":{"count":1},
	"dropped_iterations":{"count":9}}}`

// fake plays docker compose, the invariant checker and Prometheus.
type fake struct {
	t        *testing.T
	k6Exit   int
	mu       sync.Mutex // the samples run beside k6
	commands []string
}

func (f *fake) run(_ context.Context, env []string, args ...string) ([]byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(args, " ")
	f.commands = append(f.commands, line)
	switch {
	case strings.Contains(line, " up "):
		for _, want := range []string{"SIM_DRIVERS=100", "SIM_PING_INTERVAL=4s", "OTEL_EXPORTER_OTLP_ENDPOINT="} {
			if !slices.Contains(env, want) {
				f.t.Errorf("up without %s", want)
			}
		}
		if strings.Contains(strings.Join(env, " "), "test/load/compose.yaml") {
			f.t.Error("up would also start k6")
		}
	case strings.Contains(line, " k6 "):
		dir := strings.TrimSuffix(args[slices.Index(args, "--volume")+1], ":/results")
		if err := os.WriteFile(filepath.Join(dir, "summary.json"), []byte(summary), 0o600); err != nil {
			f.t.Fatal(err)
		}
		return nil, f.k6Exit, nil
	case strings.Contains(line, "stats"):
		return []byte("larica-load-order-1;150.5%;90MiB / 15GiB\nlarica-load-kafka-1;12%;1.5GiB / 15GiB\n"), 0, nil
	case strings.Contains(line, "pg_stat_activity"):
		return []byte("37\n"), 0, nil
	case strings.Contains(line, "cmd/invariants"):
		return []byte("order-1: charged twice\n"), 1, nil
	}
	return nil, 0, nil
}

func (f *fake) prometheus(w http.ResponseWriter, r *http.Request) {
	value, labels := "100", "{}"
	switch query := r.FormValue("query"); {
	case strings.Contains(query, "histogram_quantile"):
		value = "0.25"
	case strings.Contains(query, "lag"):
		value, labels = "12", `{"group":"order","topic":"payment.events"}`
	}
	_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"metric":` + labels + `,"value":[1,"` + value + `"]}]}}`))
}

func newRunner(t *testing.T, f *fake) *runner {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(f.prometheus))
	t.Cleanup(server.Close)
	return &runner{
		run: f.run, prometheus: server.URL, out: t.TempDir(),
		duration: time.Minute, sample: time.Millisecond,
	}
}

func TestMeasure(t *testing.T) {
	// k6 exits with 99 when a threshold fails, which is a result.
	f := &fake{t: t, k6Exit: 99}
	r := newRunner(t, f)
	step := report.Step{Ladder: report.Drivers, Rate: 30, Drivers: 100}
	got, err := r.measure(t.Context(), step)
	if err != nil {
		t.Fatal(err)
	}
	if got.Planned != 1800 || got.Dropped != 9 || got.CreateP95 != 42.5 || got.ErrorRate != 0.002 ||
		got.Delivered != 1790 || got.Cancelled != 0 || got.Unfinished != 1 {
		t.Errorf("from k6: %+v", got)
	}
	if got.PingP99 != 0.25 || got.Connected != 100 || got.MaxLag != 12 || got.Connections != 37 {
		t.Errorf("from the environment: %+v", got)
	}
	if got.Containers["order-1"] != (report.Usage{CPU: 150.5, MemoryMiB: 90}) || got.Containers["kafka-1"].MemoryMiB != 1536 {
		t.Errorf("containers: %v", got.Containers)
	}
	// The lag says where it was, and the CPU of all containers is added up.
	if got.LagAt != "order em payment.events" || got.TotalCPU != 162.5 {
		t.Errorf("bottleneck: %q, %v", got.LagAt, got.TotalCPU)
	}
	if !slices.Equal(got.Invariants, []string{"order-1: charged twice"}) {
		t.Errorf("invariants: %q", got.Invariants)
	}
	// Every step starts from nothing.
	if !strings.Contains(f.commands[0], "down --volumes") {
		t.Errorf("first command: %s", f.commands[0])
	}
	var saved struct {
		Result  report.Result
		Queries map[string]string
	}
	content, err := os.ReadFile(filepath.Join(r.out, "drivers-100", "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, &saved); err != nil || saved.Result.Delivered != 1790 || len(saved.Queries) != 3 {
		t.Errorf("saved %s: %v", content, err)
	}
}

func TestFailuresThatAreNotLimits(t *testing.T) {
	r := newRunner(t, &fake{t: t, k6Exit: 1})
	if _, err := r.measure(t.Context(), report.Step{Ladder: report.Drivers, Rate: 3, Drivers: 100}); err == nil {
		t.Error("a broken k6 was taken for a result")
	}
}
