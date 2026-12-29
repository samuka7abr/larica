package report

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// clusterTitle starts the section that the author writes by hand.
const clusterTitle = "## Cluster do autor" //nolint:misspell // Portuguese

//nolint:misspell // Portuguese
const clusterText = clusterTitle + `

Preenchido pelo autor depois de rodar no EKS (docs/M4.md, tarefa 10).
`

// Info says where and how a run happened.
type Info struct {
	Date        string
	Environment string
	Machine     string
	Commit      string
	Command     string
	Duration    string // of each step
}

// Markdown writes docs/CARGA.md. The section of the cluster in previous, the
// file as it was, is kept.
func Markdown(info Info, results []Result, previous string) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("# Teste de carga\n")
	line("Gerado por `make load`. Não edite à mão acima de \"Cluster do autor\".\n") //nolint:misspell // Portuguese
	line("Os números saem de uma máquina em que o gerador, o Kafka, o Postgres e os serviços dividem tudo. São **só uma referência** e não provam as metas do PRD no EKS.\n")
	line("| | |\n| --- | --- |")
	line("| Data | %s |\n| Ambiente | %s |\n| Máquina | %s |", info.Date, info.Environment, info.Machine)
	line("| Commit | `%s` |\n| Comando | `%s` |\n| Duração de cada degrau | %s |\n", info.Commit, info.Command, info.Duration) //nolint:misspell // Portuguese
	line("Limites por degrau: p95 de `POST /orders` abaixo de %d ms, menos de %s de erro, nenhum pedido sem estado final, no máximo %s dos pedidos não criados pelo gerador, p99 do ping abaixo de %.0f s, todos os entregadores conectados e o verificador de invariantes sem violação. O p99 do ping vai até a escrita no SSE e não inclui a rede até o cliente. Ele sai de um histograma cujo primeiro balde é 0,1 s: um valor de 0,10 quer dizer 0,1 s ou menos.",
		maxCreateP95, percent(maxErrorRate), percent(maxDropped), maxPingP99)

	for _, ladder := range []struct{ id, title string }{
		{Orders, "Degraus de pedidos"},
		{Drivers, "Degraus de entregadores"},
	} {
		line("\n## %s\n", ladder.title)
		writeLadder(line, ladder.id, results)
	}

	cluster := clusterText
	if at := strings.Index(previous, clusterTitle); at >= 0 {
		cluster = previous[at:]
	}
	line("\n%s", strings.TrimSuffix(cluster, "\n"))
	return b.String()
}

func writeLadder(line func(string, ...any), ladder string, results []Result) {
	var steps []Result
	for _, r := range results {
		if r.Step.Ladder == ladder {
			steps = append(steps, r)
		}
	}
	if len(steps) == 0 {
		line("Nesta execução nenhum degrau foi rodado.")
		return
	}
	line("| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |")
	line("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, r := range steps {
		verdict := "ok"
		if len(r.Violations()) > 0 {
			verdict = "violado"
		}
		ping := "sem medida"
		if r.PingP99 >= 0 {
			ping = decimal(r.PingP99)
		}
		line("| %d | %d | %.0f | %s | %s | %d | %d | %d | %s |", r.Step.Rate, r.Step.Drivers,
			r.CreateP95, ping, percent(r.ErrorRate), r.Delivered, r.Cancelled, r.Unfinished, verdict)
	}

	// The step that stopped the ladder, or else the biggest one that ran.
	last := steps[len(steps)-1]
	if violations := last.Violations(); len(violations) > 0 {
		line("\nParou em **%s**: %s.", last.Step.Name(), strings.Join(violations, "; "))
	} else {
		line("\nNenhum limite violado até **%s**.", last.Step.Name())
	}
	names := slices.Sorted(maps.Keys(last.Containers))
	if len(names) == 0 {
		return
	}
	cpu, memory := names[0], names[0]
	for _, name := range names {
		if last.Containers[name].CPU > last.Containers[cpu].CPU {
			cpu = name
		}
		if last.Containers[name].MemoryMiB > last.Containers[memory].MemoryMiB {
			memory = name
		}
	}
	lag := fmt.Sprintf("%.0f", last.MaxLag)
	if last.LagAt != "" {
		lag += " (" + last.LagAt + ")"
	}
	line("Nesse degrau, maior CPU: %s (%.0f%%); maior RAM: %s (%.0f MiB); CPU somada no pico: %.0f%% (100%% é um núcleo); lag máximo: %s; conexões no Postgres: %d.\n",
		cpu, last.Containers[cpu].CPU, memory, last.Containers[memory].MemoryMiB, last.TotalCPU, lag, last.Connections)
	line("| Container | CPU no pico | RAM no pico |\n| --- | --- | --- |")
	for _, name := range names {
		line("| %s | %.0f%% | %.0f MiB |", name, last.Containers[name].CPU, last.Containers[name].MemoryMiB)
	}
}

// decimal and percent write numbers as in Portuguese.
func decimal(v float64) string { return strings.Replace(fmt.Sprintf("%.2f", v), ".", ",", 1) }

func percent(ratio float64) string { return decimal(100*ratio) + "%" }
