// Package domain has the recorded paths that the simulated drivers follow.
package domain

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
)

//go:embed routes.json
var recorded []byte

// Point is a position in degrees, written as [latitude, longitude].
type Point struct {
	Latitude, Longitude float64
}

// MarshalJSON writes the point as a pair.
func (p Point) MarshalJSON() ([]byte, error) {
	return json.Marshal([2]float64{p.Latitude, p.Longitude})
}

// UnmarshalJSON reads what MarshalJSON writes.
func (p *Point) UnmarshalJSON(data []byte) error {
	var pair [2]float64
	if err := json.Unmarshal(data, &pair); err != nil {
		return err
	}
	p.Latitude, p.Longitude = pair[0], pair[1]
	return nil
}

// Place is one end of the recorded routes.
type Place struct {
	ID    string `json:"id"`
	Point Point  `json:"point"`
}

// Route goes from one place to another.
type Route struct {
	From   string  `json:"from"`
	To     string  `json:"to"`
	Points []Point `json:"points"`
}

// File is what "make routes" records.
type File struct {
	// Synthetic marks routes made up by hand, which follow no street.
	Synthetic   bool    `json:"synthetic"`
	Source      string  `json:"source"`
	RecordedAt  string  `json:"recorded_at"`
	Restaurants []Place `json:"restaurants"`
	Customers   []Place `json:"customers"`
	Routes      []Route `json:"routes"`
}

// Load returns the routes built into the program.
func Load() (File, error) {
	var file File
	if err := json.Unmarshal(recorded, &file); err != nil {
		return File{}, fmt.Errorf("read the recorded routes: %w", err)
	}
	if len(file.Customers) == 0 || len(file.Routes) == 0 {
		return File{}, fmt.Errorf("read the recorded routes: the file is empty")
	}
	return file, nil
}

// Path goes from one point to any other along the recorded route that costs
// the least straight line: it joins the route at its nearest point, and leaves
// it at its end. It goes straight if no route helps.
func (f File) Path(from, to Point) []Point {
	best, cost, length := []Point{from, to}, Distance(from, to), math.Inf(1)
	for _, route := range f.Routes {
		if len(route.Points) == 0 {
			continue
		}
		join, gap := 0, math.Inf(1)
		for i, point := range route.Points {
			if d := Distance(from, point); d < gap {
				join, gap = i, d
			}
		}
		rest := route.Points[join:]
		gap += Distance(rest[len(rest)-1], to)
		// Within a meter, the shortest of the routes wins.
		if gap < cost-1 || (gap < cost+1 && Length(rest) < length) {
			best = append(append([]Point{from}, rest...), to)
			cost, length = gap, Length(rest)
		}
	}
	return best
}

const earthRadius = 6_371_000

// Distance is in meters. It is precise enough inside a city.
func Distance(a, b Point) float64 {
	const radians = math.Pi / 180
	x := (b.Longitude - a.Longitude) * radians * math.Cos((a.Latitude+b.Latitude)/2*radians)
	y := (b.Latitude - a.Latitude) * radians
	return earthRadius * math.Hypot(x, y)
}

// Length of a path, in meters.
func Length(path []Point) float64 {
	var total float64
	for i := 1; i < len(path); i++ {
		total += Distance(path[i-1], path[i])
	}
	return total
}

// Along returns the point that is some meters after the start of the path,
// which must not be empty. It stops at the end.
func Along(path []Point, meters float64) Point {
	for i := 1; i < len(path); i++ {
		a, b := path[i-1], path[i]
		step := Distance(a, b)
		if meters < step {
			part := math.Max(meters, 0) / step
			return Point{a.Latitude + (b.Latitude-a.Latitude)*part, a.Longitude + (b.Longitude-a.Longitude)*part}
		}
		meters -= step
	}
	return path[len(path)-1]
}

// Encode writes the file with one route per line, so that a new recording
// gives a readable diff.
func (f File) Encode() ([]byte, error) {
	routes := f.Routes
	f.Routes = []Route{}
	head, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Write(bytes.TrimSuffix(head, []byte("[]\n}")))
	out.WriteString("[\n")
	for i, route := range routes {
		line, err := json.Marshal(route)
		if err != nil {
			return nil, err
		}
		out.WriteString("    ")
		out.Write(line)
		if i < len(routes)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("  ]\n}\n")
	return out.Bytes(), nil
}
