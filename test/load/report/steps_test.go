package report_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/test/load/report"
)

func TestLadders(t *testing.T) {
	var rates, drivers []int
	for _, step := range report.Steps() {
		switch step.Ladder {
		case report.Orders:
			rates = append(rates, step.Rate)
			// Enough drivers for every order, so that the ladder measures orders.
			if step.Drivers != 40*step.Rate {
				t.Errorf("%s: %d drivers", step.Name(), step.Drivers)
			}
		case report.Drivers:
			drivers = append(drivers, step.Drivers)
		}
	}
	if !slices.Equal(rates, []int{10, 25, 50, 100}) {
		t.Errorf("orders ladder: %v", rates)
	}
	if !slices.Equal(drivers, []int{100, 500, 1000, 2500, 5000}) {
		t.Errorf("drivers ladder: %v", drivers)
	}
}

// healthy is the result of a step that holds every limit.
func healthy(step report.Step) report.Result {
	return report.Result{
		Step: step, Planned: 1800, CreateP95: 40, ErrorRate: 0, Delivered: 1800,
		PingP99: 0.2, Connected: step.Drivers,
	}
}

func TestViolations(t *testing.T) {
	step := report.Step{Ladder: report.Drivers, Rate: 3, Drivers: 500}
	if got := healthy(step).Violations(); len(got) != 0 {
		t.Fatalf("healthy step: %v", got)
	}
	for name, break_ := range map[string]func(*report.Result){
		"p95":            func(r *report.Result) { r.CreateP95 = 300 },
		"failed":         func(r *report.Result) { r.ErrorRate = 0.01 },
		"final state":    func(r *report.Result) { r.Unfinished = 1 },
		"did not create": func(r *report.Result) { r.Dropped = 19 },
		"ping":           func(r *report.Result) { r.PingP99 = 1 },
		"measured":       func(r *report.Result) { r.PingP99 = -1 },
		"connected":      func(r *report.Result) { r.Connected = 499 },
		"order-1":        func(r *report.Result) { r.Invariants = []string{"order-1: charged twice"} },
	} {
		result := healthy(step)
		break_(&result)
		got := result.Violations()
		if len(got) != 1 || !strings.Contains(got[0], name) {
			t.Errorf("%s: %v", name, got)
		}
	}
	// Up to 1% of the orders may be dropped by the generator.
	result := healthy(step)
	result.Dropped = 18
	if got := result.Violations(); len(got) != 0 {
		t.Errorf("1%% dropped: %v", got)
	}
}

func TestEachLadderStopsAtItsFirstViolation(t *testing.T) {
	var measured []string
	measure := func(_ context.Context, step report.Step) (report.Result, error) {
		measured = append(measured, step.Name())
		result := healthy(step)
		if step.Name() == "orders-25" {
			result.Unfinished = 2
		}
		return result, nil
	}
	results, err := report.Run(t.Context(), report.Steps(), measure)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"orders-10", "orders-25", "drivers-100", "drivers-500", "drivers-1000", "drivers-2500", "drivers-5000"}
	if !slices.Equal(measured, want) || len(results) != len(want) {
		t.Errorf("measured %v, %d results", measured, len(results))
	}
}

func TestAStepThatCannotBeMeasuredStopsTheRun(t *testing.T) {
	broken := errors.New("no docker")
	calls := 0
	results, err := report.Run(t.Context(), report.Steps(), func(_ context.Context, step report.Step) (report.Result, error) {
		if calls++; calls == 2 {
			return report.Result{}, broken
		}
		return healthy(step), nil
	})
	// What was measured before is kept.
	if !errors.Is(err, broken) || len(results) != 1 || calls != 2 {
		t.Errorf("err %v, %d results, %d calls", err, len(results), calls)
	}
}
