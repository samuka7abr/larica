package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultOSRM is the demonstration server of OSRM: at most one request per
	// second, and no commercial use.
	DefaultOSRM = "https://router.project-osrm.org"
	// requestInterval keeps within the usage policy of that server.
	requestInterval = time.Second
	userAgent       = "larica-route-recorder"
	responseLimit   = 4 << 20
)

// Recorder asks an OSRM server for the routes between the places.
type Recorder struct {
	URL    string
	Client *http.Client
	Now    func() time.Time
	// Wait blocks for the duration, or until ctx is done.
	Wait func(ctx context.Context, d time.Duration) error
}

// Record returns every route, or an error.
func (r Recorder) Record(ctx context.Context) (File, error) {
	file := File{
		Source:      "OSRM, with data © OpenStreetMap contributors (ODbL 1.0)",
		RecordedAt:  r.Now().UTC().Format(time.DateOnly),
		Restaurants: restaurants,
		Customers:   customers,
	}
	var last time.Time
	add := func(from, to Place) error {
		if !last.IsZero() {
			if err := r.Wait(ctx, requestInterval-r.Now().Sub(last)); err != nil {
				return err
			}
		}
		last = r.Now()
		points, err := r.fetch(ctx, from.Point, to.Point)
		if err != nil {
			return fmt.Errorf("route from %s to %s: %w", from.ID, to.ID, err)
		}
		file.Routes = append(file.Routes, Route{From: from.ID, To: to.ID, Points: points})
		return nil
	}
	for _, restaurant := range restaurants {
		for _, customer := range customers {
			if err := add(restaurant, customer); err != nil {
				return File{}, err
			}
			if err := add(customer, restaurant); err != nil {
				return File{}, err
			}
		}
	}
	return file, nil
}

func (r Recorder) fetch(ctx context.Context, from, to Point) ([]Point, error) {
	// OSRM writes longitude first.
	url := fmt.Sprintf("%s/route/v1/driving/%f,%f;%f,%f?overview=full&geometries=geojson",
		strings.TrimRight(r.URL, "/"), from.Longitude, from.Latitude, to.Longitude, to.Latitude)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := r.Client.Do(request) //nolint:gosec // the server is chosen by whoever runs the command
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %s", response.Status)
	}
	var body struct {
		Code   string `json:"code"`
		Routes []struct {
			Geometry struct {
				Coordinates [][2]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"routes"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, responseLimit)).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode the answer: %w", err)
	}
	if body.Code != "Ok" || len(body.Routes) == 0 || len(body.Routes[0].Geometry.Coordinates) < 2 {
		return nil, fmt.Errorf("no route: code %q", body.Code)
	}
	var points []Point
	for _, pair := range body.Routes[0].Geometry.Coordinates {
		points = append(points, Point{pair[1], pair[0]})
	}
	return points, nil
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
