package report_test

import (
	"strings"
	"testing"

	"github.com/samuka7abr/larica/test/load/report"
)

var machine = report.Info{
	Machine: "4 CPUs, 15 GiB", Commit: "abc1234", Command: "make load", Date: "2026-12-29",
	Environment: "compose", Duration: "3m0s",
}

func TestMarkdown(t *testing.T) {
	ok := healthy(report.Step{Ladder: report.Orders, Rate: 10, Drivers: 300})
	bad := healthy(report.Step{Ladder: report.Orders, Rate: 25, Drivers: 750})
	bad.CreateP95, bad.MaxLag, bad.Connections = 812, 4200, 97
	bad.LagAt, bad.TotalCPU = "order on payment.events", 390
	bad.Containers = map[string]report.Usage{
		"order-1":    {CPU: 180, MemoryMiB: 90},
		"postgres-1": {CPU: 210, MemoryMiB: 512},
		"kafka-1":    {CPU: 60, MemoryMiB: 900},
	}
	text := report.Markdown(machine, []report.Result{ok, bad}, "")
	for _, want := range []string{
		"4 CPUs, 15 GiB", "abc1234", "make load", "2026-12-29", "3m0s",
		"| 10 | 300 | 40 | 0.20 | 0.00% | 1800 | 0 | 0 | ok |",
		"| 25 | 750 | 812 |",
		"Stopped at **orders-25**", "p95 of `POST /orders` at 812 ms",
		"top CPU: postgres-1 (210%)", "top RAM: kafka-1 (900 MiB)", "max lag: 4200 (order on payment.events)", "total CPU at peak: 390%", "Postgres connections: 97",
		"| order-1 | 180% | 90 MiB |",
		"No step was run", // the drivers ladder
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

func TestMarkdownWithoutAViolation(t *testing.T) {
	text := report.Markdown(machine, []report.Result{healthy(report.Step{Ladder: report.Drivers, Rate: 3, Drivers: 100})}, "")
	if !strings.Contains(text, "No limit exceeded up to **drivers-100**") {
		t.Errorf("report:\n%s", text)
	}
}

// The section of the server is written by hand, and a new run keeps it.
func TestMarkdownKeepsTheServerSection(t *testing.T) {
	before := report.Markdown(machine, nil, "")
	written := before + "\nmeasured by hand: 5000 drivers\n"
	after := report.Markdown(machine, nil, written)
	if after != written {
		t.Errorf("not kept:\n%s", after)
	}
}
