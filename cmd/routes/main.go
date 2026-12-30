// Command routes records the routes that the simulator follows. See "make
// routes".
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/samuka7abr/larica/internal/platform/backoff"
	"github.com/samuka7abr/larica/internal/simulator/adapters/osrm"
)

func main() {
	out := flag.String("out", "internal/simulator/domain/routes.json", "file to write")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := record(ctx, cmp.Or(os.Getenv("OSRM_URL"), osrm.DefaultOSRM), *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1) //nolint:gocritic // stop has nothing left to release
	}
}

// record writes nothing unless every route was found.
func record(ctx context.Context, url, out string) error {
	recorder := osrm.Recorder{
		URL: url, Client: &http.Client{Timeout: 30 * time.Second},
		Now: time.Now, Wait: backoff.Wait,
	}
	file, err := recorder.Record(ctx)
	if err != nil {
		return err
	}
	data, err := file.Encode()
	if err != nil {
		return err
	}
	return os.WriteFile(out, data, 0o644) //nolint:gosec // a file of the repository
}
