package routes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/samuka7abr/larica/internal/simulator/routes"
)

// osrm answers with a route of three points between the two that were asked.
func osrm(t *testing.T, seen func(*http.Request)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	t.Cleanup(server.Close)
	return server
}

// recorder has a clock that only moves when it is told to wait.
func recorder(url string, clock *time.Time) routes.Recorder {
	return routes.Recorder{
		URL: url, Client: http.DefaultClient,
		Now:  func() time.Time { return *clock },
		Wait: func(_ context.Context, d time.Duration) error { *clock = clock.Add(d); return nil },
	}
}

func TestRecordAsksOncePerSecondAndKeepsWhatItGets(t *testing.T) {
	clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	var asked []time.Time
	server := osrm(t, func(r *http.Request) {
		asked = append(asked, clock)
		if r.UserAgent() != "larica-route-recorder" || r.URL.Query().Get("geometries") != "geojson" {
			t.Errorf("got %q from %q", r.URL, r.UserAgent())
		}
	})

	file, err := recorder(server.URL, &clock).Record(t.Context())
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
	if first.From != file.Restaurants[0].ID || routes.Distance(first.Points[0], file.Restaurants[0].Point) > 1 {
		t.Fatalf("got %+v", first)
	}

	data, err := file.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var read routes.File
	if err := json.Unmarshal(data, &read); err != nil || len(read.Routes) != 48 || read.Routes[47].To != file.Routes[47].To {
		t.Fatalf("got %d routes, %v", len(read.Routes), err)
	}
}

func TestRecordStopsAtTheFirstFailure(t *testing.T) {
	for name, answer := range map[string]string{"error": "", "no route": `{"code":"NoRoute"}`} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if answer == "" {
					w.WriteHeader(http.StatusTooManyRequests)
				}
				_, _ = w.Write([]byte(answer))
			}))
			defer server.Close()
			clock := time.Now()
			if _, err := recorder(server.URL, &clock).Record(t.Context()); err == nil || calls != 1 {
				t.Fatalf("got %v after %d calls", err, calls)
			}
		})
	}
}

// The folder has to say where the data in it came from.
func TestTheFolderExplainsTheRecordedFile(t *testing.T) {
	file, err := routes.Load()
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"OpenStreetMap", "ODbL 1.0", "make routes", file.RecordedAt} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("the README does not mention %q", want)
		}
	}
	if file.Synthetic != strings.Contains(string(readme), "synthetic") {
		t.Errorf("the README and the file disagree about synthetic = %v", file.Synthetic)
	}
}

func TestPath(t *testing.T) {
	at := func(x, y float64) routes.Point { return routes.Point{Latitude: y / 1000, Longitude: x / 1000} }
	file := routes.File{Routes: []routes.Route{
		{Points: []routes.Point{at(0, 0), at(0, 10), at(10, 10)}},
		{Points: []routes.Point{at(10, 10), at(10, 0), at(0, 0)}},
	}}
	for name, tt := range map[string]struct {
		from, to routes.Point
		want     []routes.Point
	}{
		"along the route":     {at(0, 0), at(10, 10), []routes.Point{at(0, 0), at(0, 0), at(0, 10), at(10, 10), at(10, 10)}},
		"from the middle":     {at(0, 10), at(10, 10), []routes.Point{at(0, 10), at(0, 10), at(10, 10), at(10, 10)}},
		"to an unknown place": {at(0, 0), at(11, 10), []routes.Point{at(0, 0), at(0, 0), at(0, 10), at(10, 10), at(11, 10)}},
		"no route helps":      {at(3, 3), at(4, 3), []routes.Point{at(3, 3), at(4, 3)}},
	} {
		if got := file.Path(tt.from, tt.to); fmt.Sprint(got) != fmt.Sprint(tt.want) {
			t.Errorf("%s: got %v, want %v", name, got, tt.want)
		}
	}
}

func TestAlong(t *testing.T) {
	path := []routes.Point{{Latitude: 0}, {Latitude: 0.01}, {Latitude: 0.01, Longitude: 0.01}}
	leg := routes.Distance(path[0], path[1])
	for meters, want := range map[float64]routes.Point{
		-1: path[0], 0: path[0], leg / 2: {Latitude: 0.005}, leg * 1.5: {Latitude: 0.01, Longitude: 0.005}, leg * 3: path[2],
	} {
		if got := routes.Along(path, meters); math.Abs(got.Latitude-want.Latitude) > 1e-6 || math.Abs(got.Longitude-want.Longitude) > 1e-6 {
			t.Errorf("at %f m: got %v, want %v", meters, got, want)
		}
	}
}
