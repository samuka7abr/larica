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
	bad.LagAt, bad.TotalCPU = "order em payment.events", 390
	bad.Containers = map[string]report.Usage{
		"order-1":    {CPU: 180, MemoryMiB: 90},
		"postgres-1": {CPU: 210, MemoryMiB: 512},
		"kafka-1":    {CPU: 60, MemoryMiB: 900},
	}
	text := report.Markdown(machine, []report.Result{ok, bad}, "")
	for _, want := range []string{
		"4 CPUs, 15 GiB", "abc1234", "make load", "2026-12-29", "3m0s",
		"| 10 | 300 | 40 | 0,20 | 0,00% | 1800 | 0 | 0 | ok |",
		"| 25 | 750 | 812 |",
		"Parou em **orders-25**", "p95 de `POST /orders` em 812 ms",
		"maior CPU: postgres-1 (210%)", "maior RAM: kafka-1 (900 MiB)", "lag máximo: 4200 (order em payment.events)", "CPU somada no pico: 390%", "conexões no Postgres: 97",
		"| order-1 | 180% | 90 MiB |",
		"nenhum degrau foi rodado", // the drivers ladder
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

func TestMarkdownWithoutAViolation(t *testing.T) {
	text := report.Markdown(machine, []report.Result{healthy(report.Step{Ladder: report.Drivers, Rate: 3, Drivers: 100})}, "")
	if !strings.Contains(text, "Nenhum limite violado até **drivers-100**") {
		t.Errorf("report:\n%s", text)
	}
}

// The section of the cluster is written by hand, and a new run keeps it.
func TestMarkdownKeepsTheClusterSection(t *testing.T) {
	before := report.Markdown(machine, nil, "")
	written := before + "\nmedido à mão: 5000 entregadores\n"
	after := report.Markdown(machine, nil, written)
	if after != written {
		t.Errorf("not kept:\n%s", after)
	}
}
