package postgres_test

import (
	"runtime"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestPoolSize(t *testing.T) {
	t.Parallel()
	databaseURL := testenv.Database(t)
	own := int32(max(4, runtime.NumCPU())) //nolint:gosec // a number of CPUs
	for name, test := range map[string]struct {
		url     string
		options []postgres.Option
		want    int32
	}{
		"default":                   {databaseURL, nil, own},
		"at least":                  {databaseURL, []postgres.Option{postgres.AtLeast(own + 5)}, own + 5},
		"already bigger":            {databaseURL, []postgres.Option{postgres.AtLeast(1)}, own},
		"the URL has the last word": {databaseURL + "&pool_max_conns=3", []postgres.Option{postgres.AtLeast(own + 5)}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			pool, err := postgres.Open(t.Context(), test.url, test.options...)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if got := pool.Config().MaxConns; got != test.want {
				t.Errorf("got %d connections, want %d", got, test.want)
			}
		})
	}
}
