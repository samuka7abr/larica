// Command invariants checks what must still be true after a failure or a load
// test (docs/ARCHITECTURE.md). It only reads.
//
// It prints one violation per line, "<order_id>: <problem>", and exits with 0
// if there is none, 1 if there is any, and 2 if it could not check.
//
// The addresses come from ORDER_DATABASE_URL, PAYMENT_DATABASE_URL and
// KAFKA_BROKERS.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/samuka7abr/larica/internal/invariants"
)

const (
	exitHolds = iota
	exitViolated
	exitUnknown
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, arguments []string, getenv func(string) string, stdout, stderr io.Writer) int {
	report, err := check(ctx, arguments, getenv, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "could not check:", err)
		return exitUnknown
	}
	for _, violation := range report.Violations {
		_, _ = fmt.Fprintln(stdout, violation)
	}
	_, _ = fmt.Fprintf(stderr, "%d orders checked, %d violations\n", report.Orders, len(report.Violations))
	if len(report.Violations) > 0 {
		return exitViolated
	}
	return exitHolds
}

func check(ctx context.Context, arguments []string, getenv func(string) string, stderr io.Writer) (invariants.Report, error) {
	var none invariants.Report
	flags := flag.NewFlagSet("invariants", flag.ContinueOnError)
	flags.SetOutput(stderr)
	since := flags.String("since", "", "when the test started, as 2006-01-02T15:04:05Z (required)")
	accepted := flags.String("accepted", "", "file with the IDs of the accepted orders, one per line")
	wait := flags.Duration("wait", 0, "how long to wait for everything to hold")
	nearby := flags.Bool("require-nearby", false, "require one arrival notice for each delivered order")
	if err := flags.Parse(arguments); err != nil {
		return none, err
	}

	options := invariants.Options{RequireNearby: *nearby}
	var err error
	if options.Since, err = time.Parse(time.RFC3339, *since); err != nil {
		return none, fmt.Errorf("-since: %w", err)
	}
	if *accepted != "" {
		if options.Accepted, err = readIDs(*accepted); err != nil {
			return none, fmt.Errorf("-accepted: %w", err)
		}
	}
	values := map[string]string{}
	for _, name := range []string{"ORDER_DATABASE_URL", "PAYMENT_DATABASE_URL", "KAFKA_BROKERS"} {
		if values[name] = getenv(name); values[name] == "" {
			return none, errors.New(name + " is not set")
		}
	}

	// The pools connect on first use, so that -wait also covers a database
	// that is still coming back.
	orders, err := pgxpool.New(ctx, values["ORDER_DATABASE_URL"])
	if err != nil {
		return none, fmt.Errorf("ORDER_DATABASE_URL: %w", err)
	}
	defer orders.Close()
	payments, err := pgxpool.New(ctx, values["PAYMENT_DATABASE_URL"])
	if err != nil {
		return none, fmt.Errorf("PAYMENT_DATABASE_URL: %w", err)
	}
	defer payments.Close()

	checker := invariants.New(orders, payments, values["KAFKA_BROKERS"])
	checker.Retrying = func(report invariants.Report, err error) {
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "waiting:", err)
			return
		}
		_, _ = fmt.Fprintf(stderr, "waiting: %d violations\n", len(report.Violations))
	}
	return checker.Wait(ctx, options, *wait)
}

func readIDs(path string) ([]uuid.UUID, error) {
	content, err := os.ReadFile(path) //nolint:gosec // the file is chosen by whoever runs the command
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, field := range strings.Fields(string(content)) {
		id, err := uuid.Parse(field)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", field, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}
