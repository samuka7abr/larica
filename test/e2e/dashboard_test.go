//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const (
	gateway    = "http://localhost:8082"
	grafana    = "http://localhost:3000"
	prometheus = "http://localhost:9090"
)

func getJSON(t *testing.T, address string, into any) error {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	authorizeGrafana(request)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", address, response.Status)
	}
	return json.NewDecoder(response.Body).Decode(into)
}

// The dashboards that Grafana loaded by itself have data in every panel.
func TestDashboardsHaveData(t *testing.T) {
	var panels []panel
	for uid, want := range map[string]int{"larica": 4, "larica-realtime": 5} {
		var loaded struct {
			Dashboard struct{ Panels []panel }
		}
		if err := getJSON(t, grafana+"/api/dashboards/uid/"+uid, &loaded); err != nil {
			t.Fatal(err)
		}
		if n := len(loaded.Dashboard.Panels); n != want {
			t.Fatalf("%s: got %d panels, want %d", uid, n, want)
		}
		panels = append(panels, loaded.Dashboard.Panels...)
	}

	testenv.Eventually(t, 2*patience, func() error {
		// A rate needs changes, and the latency needs a customer who watches.
		id := createOrders(t, 1)[0]
		follow(t, id)
		waitFinal(t, patience, []string{id})
		for _, panel := range panels {
			for _, target := range panel.Targets {
				if !hasData(t, target.Expr) {
					return fmt.Errorf("%s: no data for %s", panel.Title, target.Expr)
				}
			}
		}
		// The gateway has no group, and reports its lag under its own name.
		if !hasData(t, `larica_consumer_lag{group="realtime"}`) {
			return errors.New("no lag of the gateway")
		}
		return nil
	})
}

type panel struct {
	Title   string
	Targets []struct{ Expr string }
}

// hasData reports whether Prometheus has a number to show for the query.
func hasData(t *testing.T, expression string) bool {
	t.Helper()
	query := strings.ReplaceAll(expression, "$__rate_interval", "1m")
	var answer struct {
		Data struct{ Result []struct{ Value [2]any } }
	}
	if err := getJSON(t, prometheus+"/api/v1/query?query="+url.QueryEscape(query), &answer); err != nil {
		t.Log(err)
		return false
	}
	for _, series := range answer.Data.Result {
		if series.Value[1] != "NaN" {
			return true
		}
	}
	return false
}

// follow watches the order as its customer does, until the gateway ends the
// stream because the order did.
func follow(t *testing.T, id string) {
	t.Helper()
	token := customerToken(t, patience)
	testenv.Eventually(t, patience, func() error {
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, gateway+"/tracking/orders/"+id, nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		// The gateway learns of a new order a moment after it is created.
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("follow %s: %s", id, response.Status)
		}
		_, err = io.Copy(io.Discard, response.Body)
		return err
	})
}

func TestMetricsAreNotPublic(t *testing.T) {
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, api+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("got %s", response.Status)
	}
}
