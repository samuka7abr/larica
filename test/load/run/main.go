// Command run is "make load": it climbs the ladders of test/load/report on
// Docker Compose and writes docs/CARGA.md.
//
// Each step gets a new environment, in a Compose project of its own, so that
// the data of "make up" is never touched. The two cannot run at once, since
// they use the same ports.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/samuka7abr/larica/test/load/report"
)

const project = "larica-load"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := climb(ctx)
	stop()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func climb(ctx context.Context) error {
	date := time.Now().Format(time.DateOnly)
	duration := flag.Duration("duration", 3*time.Minute, "how long each step creates orders")
	out := flag.String("out", "test/load/results/"+date+"-compose", "where the results go")
	doc := flag.String("doc", "docs/CARGA.md", "the report")
	flag.Parse()

	r := &runner{
		run: command, prometheus: "http://localhost:9090", out: *out,
		duration: *duration, sample: 10 * time.Second,
	}
	commit, _, err := command(ctx, nil, "git", "rev-parse", "--short", "HEAD")
	if err != nil {
		return err
	}
	info := report.Info{
		Date: date, Environment: "Docker Compose", Machine: machine(), Commit: strings.TrimSpace(string(commit)),
		Command:  strings.TrimSpace("make load " + strings.Join(os.Args[1:], " ")),
		Duration: duration.String(),
	}

	results, err := report.Run(ctx, report.Steps(), r.measure)
	// Without the cancellation, so that an interrupted run cleans up too.
	_, _, down := r.compose(context.WithoutCancel(ctx), nil, "down", "--volumes")
	if len(results) == 0 {
		return errors.Join(err, down)
	}
	previous, readErr := os.ReadFile(*doc) //nolint:gosec // chosen by whoever runs the command
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return errors.Join(err, readErr)
	}
	text := report.Markdown(info, results, string(previous))
	return errors.Join(err, down, os.WriteFile(*doc, []byte(text), 0o644)) //nolint:gosec // a document of the repository
}

// command runs a program and returns what it printed and its exit code. The
// error is only for a program that did not run or was interrupted.
func command(ctx context.Context, env []string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // fixed programs
	cmd.Env = append(os.Environ(), env...)
	var stdout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		return stdout.Bytes(), exit.ExitCode(), nil
	}
	return stdout.Bytes(), 0, err
}

// machine describes this computer for the report.
func machine() string {
	description := fmt.Sprintf("%d CPUs, %s/%s", runtime.NumCPU(), runtime.GOOS, runtime.GOARCH)
	content, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return description
	}
	for line := range strings.Lines(string(content)) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "MemTotal:" {
			if kib, err := strconv.Atoi(fields[1]); err == nil {
				description += fmt.Sprintf(", %.0f GiB de RAM", float64(kib)/(1<<20))
			}
		}
	}
	return description
}
