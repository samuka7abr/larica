//go:build e2e

package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const (
	grafana    = "http://localhost:3000"
	prometheus = "http://localhost:9090"
)

func getJSON(t *testing.T, address string, into any) error {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	if err != nil {
		return err
	}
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

// The dashboard that Grafana loaded by itself has data in every panel.
func TestDashboardShowsTheOrders(t *testing.T) {
	var loaded struct {
		Dashboard struct {
			Panels []struct {
				Title   string
				Targets []struct{ Expr string }
			}
		}
	}
	if err := getJSON(t, grafana+"/api/dashboards/uid/larica", &loaded); err != nil {
		t.Fatal(err)
	}
	if n := len(loaded.Dashboard.Panels); n != 4 {
		t.Fatalf("got %d panels, want 4", n)
	}

	testenv.Eventually(t, patience, func() error {
		waitFinal(t, patience, createOrders(t, 1)) // a rate needs changes
		for _, panel := range loaded.Dashboard.Panels {
			for _, target := range panel.Targets {
				query := strings.ReplaceAll(target.Expr, "$__rate_interval", "1m")
				var answer struct {
					Data struct{ Result []struct{ Value [2]any } }
				}
				if err := getJSON(t, prometheus+"/api/v1/query?query="+url.QueryEscape(query), &answer); err != nil {
					return err
				}
				hasValue := false
				for _, series := range answer.Data.Result {
					hasValue = hasValue || series.Value[1] != "NaN"
				}
				if !hasValue {
					return fmt.Errorf("%s: no data for %s", panel.Title, query)
				}
			}
		}
		return nil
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
