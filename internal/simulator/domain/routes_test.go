package domain_test

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/simulator/domain"
)

// The folder has to say where the data in it came from.
func TestTheFolderExplainsTheRecordedFile(t *testing.T) {
	file, err := domain.Load()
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
	at := func(x, y float64) domain.Point { return domain.Point{Latitude: y / 1000, Longitude: x / 1000} }
	file := domain.File{Routes: []domain.Route{
		{Points: []domain.Point{at(0, 0), at(0, 10), at(10, 10)}},
		{Points: []domain.Point{at(10, 10), at(10, 0), at(0, 0)}},
	}}
	for name, tt := range map[string]struct {
		from, to domain.Point
		want     []domain.Point
	}{
		"along the route":     {at(0, 0), at(10, 10), []domain.Point{at(0, 0), at(0, 0), at(0, 10), at(10, 10), at(10, 10)}},
		"from the middle":     {at(0, 10), at(10, 10), []domain.Point{at(0, 10), at(0, 10), at(10, 10), at(10, 10)}},
		"to an unknown place": {at(0, 0), at(11, 10), []domain.Point{at(0, 0), at(0, 0), at(0, 10), at(10, 10), at(11, 10)}},
		"no route helps":      {at(3, 3), at(4, 3), []domain.Point{at(3, 3), at(4, 3)}},
	} {
		if got := file.Path(tt.from, tt.to); fmt.Sprint(got) != fmt.Sprint(tt.want) {
			t.Errorf("%s: got %v, want %v", name, got, tt.want)
		}
	}
}

func TestAlong(t *testing.T) {
	path := []domain.Point{{Latitude: 0}, {Latitude: 0.01}, {Latitude: 0.01, Longitude: 0.01}}
	leg := domain.Distance(path[0], path[1])
	for meters, want := range map[float64]domain.Point{
		-1: path[0], 0: path[0], leg / 2: {Latitude: 0.005}, leg * 1.5: {Latitude: 0.01, Longitude: 0.005}, leg * 3: path[2],
	} {
		if got := domain.Along(path, meters); math.Abs(got.Latitude-want.Latitude) > 1e-6 || math.Abs(got.Longitude-want.Longitude) > 1e-6 {
			t.Errorf("at %f m: got %v, want %v", meters, got, want)
		}
	}
}
