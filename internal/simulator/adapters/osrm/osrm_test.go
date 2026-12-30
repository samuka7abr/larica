package osrm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/simulator/adapters/osrm"
	"github.com/samuka7abr/larica/internal/simulator/domain"
)

// server answers with a route of three points between the two that were asked.
func server(t *testing.T, seen func(*http.Request)) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen(r)
		var from, to [2]float64
		pair := strings.TrimPrefix(r.URL.Path, "/route/v1/driving/")
		if _, err := fmt.Sscanf(pair, "%f,%f;%f,%f", &from[0], &from[1], &to[0], &to[1]); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		middle := [2]float64{from[0], to[1]}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "Ok", "routes": []any{
			map[string]any{"geometry": map[string]any{"coordinates": [][2]float64{from, middle, to}}},
		}})
	}))
	t.Cleanup(s.Close)
	return s
}

// recorder has a clock that only moves when it is told to wait.
func recorder(url string, clock *time.Time) osrm.Recorder {
	return osrm.Recorder{
		URL: url, Client: http.DefaultClient,
		Now:  func() time.Time { return *clock },
		Wait: func(_ context.Context, d time.Duration) error { *clock = clock.Add(d); return nil },
	}
}

func TestRecordAsksOncePerSecondAndKeepsWhatItGets(t *testing.T) {
	clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	var asked []time.Time
	s := server(t, func(r *http.Request) {
		asked = append(asked, clock)
		if r.UserAgent() != "larica-route-recorder" || r.URL.Query().Get("geometries") != "geojson" {
			t.Errorf("got %q from %q", r.URL, r.UserAgent())
		}
	})

	file, err := recorder(s.URL, &clock).Record(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 48 || len(file.Routes) != 48 || file.Synthetic {
		t.Fatalf("%d requests, %d routes, synthetic %v", len(asked), len(file.Routes), file.Synthetic)
	}
	for i := 1; i < len(asked); i++ {
		if gap := asked[i].Sub(asked[i-1]); gap < time.Second {
			t.Fatalf("request %d came %s after the one before", i, gap)
		}
	}
	// Latitude and longitude are not swapped on the way.
	first := file.Routes[0]
	if first.From != file.Restaurants[0].ID || domain.Distance(first.Points[0], file.Restaurants[0].Point) > 1 {
		t.Fatalf("got %+v", first)
	}

	data, err := file.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var read domain.File
	if err := json.Unmarshal(data, &read); err != nil || len(read.Routes) != 48 || read.Routes[47].To != file.Routes[47].To {
		t.Fatalf("got %d routes, %v", len(read.Routes), err)
	}
}

func TestRecordStopsAtTheFirstFailure(t *testing.T) {
	for name, answer := range map[string]string{"error": "", "no route": `{"code":"NoRoute"}`} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if answer == "" {
					w.WriteHeader(http.StatusTooManyRequests)
				}
				_, _ = w.Write([]byte(answer))
			}))
			defer s.Close()
			clock := time.Now()
			if _, err := recorder(s.URL, &clock).Record(t.Context()); err == nil || calls != 1 {
				t.Fatalf("got %v after %d calls", err, calls)
			}
		})
	}
}
