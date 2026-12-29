package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/samuka7abr/larica/test/load/report"
)

// k6 exits with this code when a threshold fails, which the report judges.
const thresholdsFailed = 99

type runner struct {
	run        func(ctx context.Context, env []string, args ...string) ([]byte, int, error)
	prometheus string
	out        string
	duration   time.Duration
	sample     time.Duration // between two readings of the containers
}

// compose runs docker compose on the project of the load tests. The files of
// COMPOSE_FILE are kept, and files are added to them.
func (r *runner) compose(ctx context.Context, env []string, args ...string) ([]byte, int, error) {
	base := os.Getenv("COMPOSE_FILE")
	if base == "" {
		base = "compose.yaml"
	}
	if len(args) > 0 && args[0] == "run" {
		base += ":test/load/compose.yaml"
	}
	env = append([]string{"COMPOSE_PROJECT_NAME=" + project, "COMPOSE_FILE=" + base}, env...)
	return r.run(ctx, env, append([]string{"docker", "compose"}, args...)...)
}

// must turns a failed exit into an error.
func must(out []byte, code int, err error) ([]byte, error) {
	if err == nil && code != 0 {
		err = fmt.Errorf("exit status %d", code)
	}
	return out, err
}

// measure runs one step on a new environment.
func (r *runner) measure(ctx context.Context, step report.Step) (report.Result, error) {
	result := report.Result{Step: step, Planned: step.Rate * int(r.duration.Seconds()), Containers: map[string]report.Usage{}}
	dir, err := filepath.Abs(filepath.Join(r.out, step.Name()))
	if err != nil {
		return result, err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return result, err
	}
	if _, err := must(r.compose(ctx, nil, "down", "--volumes")); err != nil {
		return result, fmt.Errorf("remove the environment: %w", err)
	}
	environment := []string{
		"SIM_DRIVERS=" + strconv.Itoa(step.Drivers), "SIM_PING_INTERVAL=4s",
		"OTEL_EXPORTER_OTLP_ENDPOINT=", // traces off, as in the charts
	}
	if _, err := must(r.compose(ctx, environment, "up", "--build", "--detach", "--wait")); err != nil {
		return result, fmt.Errorf("start the environment: %w", err)
	}
	if err := r.waitForDrivers(ctx, step.Drivers); err != nil {
		return result, err
	}

	start := time.Now()
	sampling, stop := context.WithCancel(ctx)
	sampled := make(chan error, 1)
	go func() { sampled <- r.watch(sampling, &result) }()
	_, code, err := r.compose(ctx, environment, "run", "--rm", "--no-deps",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--volume", dir+":/results",
		"--env", "RATE="+strconv.Itoa(step.Rate), "--env", "DURATION="+r.duration.String(),
		"k6", "run", "--summary-export", "/results/summary.json", "/scripts/orders.js")
	stop()
	sampleErr := <-sampled
	if err == nil && code != 0 && code != thresholdsFailed {
		err = fmt.Errorf("exit status %d", code)
	}
	if err != nil {
		return result, fmt.Errorf("k6: %w", err)
	}
	if sampleErr != nil {
		return result, sampleErr
	}
	if err := readSummary(filepath.Join(dir, "summary.json"), &result); err != nil {
		return result, err
	}
	queries, err := r.query(ctx, time.Since(start), &result)
	if err != nil {
		return result, err
	}
	if result.Invariants, err = r.check(ctx, start); err != nil {
		return result, err
	}
	saved, err := json.MarshalIndent(map[string]any{"result": result, "queries": queries}, "", "  ")
	if err != nil {
		return result, err
	}
	return result, os.WriteFile(filepath.Join(dir, "result.json"), append(saved, '\n'), 0o600)
}

// waitForDrivers gives the simulator some time to connect. A step that does not
// get them all goes on, and breaks that limit.
func (r *runner) waitForDrivers(ctx context.Context, drivers int) error {
	deadline := time.After(2 * time.Minute)
	tick := time.NewTicker(r.sample)
	defer tick.Stop()
	for {
		connected, _, err := r.instant(ctx, "sum(larica_connected_drivers)")
		if err == nil && connected >= float64(drivers) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return err
		case <-tick.C:
		}
	}
}

// watch keeps the peaks of the containers until ctx is done. It reads them at
// least once.
func (r *runner) watch(ctx context.Context, result *report.Result) error {
	tick := time.NewTicker(r.sample)
	defer tick.Stop()
	for {
		if err := r.read(context.WithoutCancel(ctx), result); err != nil {
			return fmt.Errorf("read the containers: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (r *runner) read(ctx context.Context, result *report.Result) error {
	stats, err := must(r.run(ctx, nil, "docker", "stats", "--no-stream", "--format", "{{.Name}};{{.CPUPerc}};{{.MemUsage}}"))
	if err != nil {
		return err
	}
	total := 0.0
	for line := range strings.Lines(string(stats)) {
		fields := strings.Split(strings.TrimSpace(line), ";")
		if len(fields) != 3 || !strings.HasPrefix(fields[0], project+"-") {
			continue
		}
		cpu, err := strconv.ParseFloat(strings.TrimSuffix(fields[1], "%"), 64)
		if err != nil {
			continue // a container that is starting or stopping shows "--"
		}
		used, _, _ := strings.Cut(fields[2], " / ")
		name := strings.TrimPrefix(fields[0], project+"-")
		if strings.HasPrefix(name, "k6-run-") {
			name = "k6" // the generator, named at random
		}
		total += cpu
		peak := result.Containers[name]
		result.Containers[name] = report.Usage{CPU: max(peak.CPU, cpu), MemoryMiB: max(peak.MemoryMiB, mebibytes(used))}
	}
	result.TotalCPU = max(result.TotalCPU, total)
	out, err := must(r.compose(ctx, nil, "exec", "-T", "postgres", "psql", "-U", "postgres", "-tAc",
		"select count(*) from pg_stat_activity where datname is not null"))
	if err != nil {
		return err
	}
	connections, err := strconv.Atoi(strings.TrimSpace(string(out)))
	result.Connections = max(result.Connections, connections)
	return err
}

// mebibytes reads a size as "docker stats" writes it, such as "1.5GiB".
func mebibytes(size string) float64 {
	for suffix, factor := range map[string]float64{"KiB": 1.0 / 1024, "MiB": 1, "GiB": 1024} {
		if number, ok := strings.CutSuffix(size, suffix); ok {
			value, _ := strconv.ParseFloat(number, 64)
			return value * factor
		}
	}
	return 0 // bytes, too small to matter
}

func readSummary(path string, result *report.Result) error {
	content, err := os.ReadFile(path) //nolint:gosec // written by k6 just now
	if err != nil {
		return err
	}
	var summary struct {
		Metrics map[string]struct {
			P95   float64 `json:"p(95)"`
			Value float64 `json:"value"`
			Count int     `json:"count"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(content, &summary); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	// A counter that was never incremented is not there, and is zero.
	metrics := summary.Metrics
	create, ok := metrics["http_req_duration{name:create}"]
	if !ok {
		return errors.New(path + " has no latency of the creation of orders")
	}
	result.CreateP95, result.ErrorRate = create.P95, metrics["http_req_failed"].Value
	result.Delivered, result.Cancelled = metrics["orders_delivered"].Count, metrics["orders_cancelled"].Count
	result.Unfinished, result.Dropped = metrics["orders_unfinished"].Count, metrics["dropped_iterations"].Count
	return nil
}

// query reads from Prometheus what happened during the last elapsed time, and
// returns the queries, for the record.
func (r *runner) query(ctx context.Context, elapsed time.Duration, result *report.Result) (map[string]string, error) {
	window := fmt.Sprintf("[%ds]", int(elapsed.Seconds())+1)
	queries := map[string]string{
		"ping_p99_s":        "histogram_quantile(0.99, sum by (le) (increase(larica_location_latency_seconds_bucket" + window + ")))",
		"drivers_connected": "sum(max_over_time(larica_connected_drivers" + window + "))",
		"max_consumer_lag":  "topk(1, max_over_time(larica_consumer_lag" + window + "))",
	}
	values := map[string]float64{}
	for name, query := range queries {
		value, labels, err := r.instant(ctx, query)
		if err != nil {
			return nil, err
		}
		if name == "max_consumer_lag" && labels["topic"] != "" {
			result.LagAt = labels["group"] + " em " + labels["topic"]
		}
		values[name] = value
	}
	result.PingP99 = values["ping_p99_s"]
	result.Connected = int(max(0, values["drivers_connected"]))
	result.MaxLag = max(0, values["max_consumer_lag"])
	return queries, nil
}

// instant runs a query with one value, and returns it with its labels, or -1 if
// there is none.
func (r *runner) instant(ctx context.Context, query string) (float64, map[string]string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.prometheus+"/api/v1/query?"+url.Values{"query": {query}}.Encode(), nil)
	if err != nil {
		return 0, nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, fmt.Errorf("prometheus: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	var answer struct {
		Status string
		Data   struct {
			Result []struct {
				Metric map[string]string
				Value  []any
			}
		}
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil || answer.Status != "success" {
		return 0, nil, fmt.Errorf("prometheus: %s for %s, %w", response.Status, query, err)
	}
	if len(answer.Data.Result) == 0 || len(answer.Data.Result[0].Value) != 2 {
		return -1, nil, nil
	}
	text, _ := answer.Data.Result[0].Value[1].(string)
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) {
		return -1, nil, err
	}
	return value, answer.Data.Result[0].Metric, nil
}

// check runs the invariant checker over the orders created since start.
func (r *runner) check(ctx context.Context, start time.Time) ([]string, error) {
	database := func(name string) string {
		return fmt.Sprintf("%s_DATABASE_URL=postgres://%s:%s@localhost:5432/%s?sslmode=disable",
			strings.ToUpper(name), name, os.Getenv(strings.ToUpper(name)+"_DB_PASSWORD"), name)
	}
	env := []string{database("order"), database("payment"), "KAFKA_BROKERS=localhost:9092"}
	out, code, err := r.run(ctx, env, "go", "run", "./cmd/invariants",
		"-since", start.UTC().Format(time.RFC3339), "-wait", "5m")
	if err != nil {
		return nil, fmt.Errorf("invariants: %w", err)
	}
	var violations []string
	for line := range strings.Lines(string(out)) {
		violations = append(violations, strings.TrimSpace(line))
	}
	if code != 0 && len(violations) == 0 {
		return nil, errors.New("the invariants could not be checked")
	}
	return violations, nil
}
