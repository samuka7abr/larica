// Package report holds the load ladders, their limits and the report that
// comes out of them. It measures nothing by itself (see test/load/run).
package report

import (
	"context"
	"fmt"
	"strings"
)

// The two ladders of docs/CARGA.md.
const (
	Orders  = "orders"  // orders per second, with drivers to spare
	Drivers = "drivers" // simulated drivers, at a fixed rate of orders
)

const (
	// Along the recorded streets a delivery takes some 28 s, so this many
	// drivers per order per second keep orders from waiting for one.
	driversPerOrder = 40
	// 100 drivers can still take this many orders per second, so the whole
	// ladder of drivers runs under the same orders.
	driversLadderRate = 3
)

// The limits of each step.
const (
	maxCreateP95 = 300  // ms
	maxErrorRate = 0.01 // of the requests
	maxPingP99   = 1.0  // s
	maxDropped   = 0.01 // of the planned orders
)

// Step is one rung of a ladder.
type Step struct {
	Ladder  string `json:"ladder"`
	Rate    int    `json:"rate"`    // orders per second
	Drivers int    `json:"drivers"` // simulated
}

// Name identifies the step, as in "orders-25".
func (s Step) Name() string {
	if s.Ladder == Drivers {
		return fmt.Sprintf("%s-%d", s.Ladder, s.Drivers)
	}
	return fmt.Sprintf("%s-%d", s.Ladder, s.Rate)
}

// Steps returns both ladders, each from the smallest step up.
func Steps() []Step {
	var steps []Step
	for _, rate := range []int{10, 25, 50, 100} {
		steps = append(steps, Step{Ladder: Orders, Rate: rate, Drivers: driversPerOrder * rate})
	}
	for _, drivers := range []int{100, 500, 1000, 2500, 5000} {
		steps = append(steps, Step{Ladder: Drivers, Rate: driversLadderRate, Drivers: drivers})
	}
	return steps
}

// Usage is the peak of one container during a step.
type Usage struct {
	CPU       float64 `json:"cpu"` // percent of one core
	MemoryMiB float64 `json:"memory_mib"`
}

// Result is what was measured in one step.
type Result struct {
	Step      Step    `json:"step"`
	Planned   int     `json:"planned"` // orders that the rate asks for
	Dropped   int     `json:"dropped"` // that the generator could not start
	CreateP95 float64 `json:"create_p95_ms"`
	ErrorRate float64 `json:"error_rate"`
	Delivered int     `json:"delivered"`
	Cancelled int     `json:"cancelled"`
	// Unfinished orders had no final state in time.
	Unfinished int `json:"unfinished"`
	// PingP99 is in seconds, and negative if no position reached a customer.
	PingP99   float64 `json:"ping_p99_s"`
	Connected int     `json:"drivers_connected"`
	MaxLag    float64 `json:"max_consumer_lag"`
	LagAt     string  `json:"max_consumer_lag_at"` // group and topic
	// TotalCPU is the highest sum of the containers in one reading.
	TotalCPU    float64          `json:"total_cpu"`
	Connections int              `json:"postgres_connections"`
	Containers  map[string]Usage `json:"containers"`
	Invariants  []string         `json:"invariant_violations"`
}

// Violations says which limits the step broke, in the words of the report.
func (r Result) Violations() []string {
	var violations []string
	violated := func(format string, args ...any) {
		violations = append(violations, fmt.Sprintf(format, args...))
	}
	if r.CreateP95 >= maxCreateP95 {
		violated("p95 de `POST /orders` em %.0f ms", r.CreateP95)
	}
	if r.ErrorRate >= maxErrorRate {
		violated("%s de erro nas requisições", percent(r.ErrorRate))
	}
	if r.Unfinished > 0 {
		violated("%d pedidos sem estado final", r.Unfinished)
	}
	if float64(r.Dropped) > maxDropped*float64(r.Planned) {
		violated("o gerador não criou %d de %d pedidos", r.Dropped, r.Planned)
	}
	switch {
	case r.PingP99 < 0:
		violated("nenhum ping medido até o cliente")
	case r.PingP99 >= maxPingP99:
		violated("p99 do ping em %s s", decimal(r.PingP99))
	}
	if r.Connected < r.Step.Drivers {
		violated("só %d de %d entregadores conectados", r.Connected, r.Step.Drivers)
	}
	if len(r.Invariants) > 0 {
		violated("%d invariantes violadas, a primeira: %s", len(r.Invariants), strings.TrimSpace(r.Invariants[0]))
	}
	return violations
}

// Measure runs one step on a fresh environment.
type Measure func(context.Context, Step) (Result, error)

// Run climbs the ladders, leaving each one at its first step that breaks a
// limit. An error stops everything, and the results before it are returned.
func Run(ctx context.Context, steps []Step, measure Measure) ([]Result, error) {
	var results []Result
	broken := map[string]bool{}
	for _, step := range steps {
		if broken[step.Ladder] {
			continue
		}
		result, err := measure(ctx, step)
		if err != nil {
			return results, fmt.Errorf("%s: %w", step.Name(), err)
		}
		results = append(results, result)
		broken[step.Ladder] = len(result.Violations()) > 0
	}
	return results, nil
}
