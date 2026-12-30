package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/samuka7abr/larica/internal/realtime/adapters/httpapi"
)

func get(handler http.Handler, path string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
	return response
}

func page(t *testing.T, tiles string) http.Handler {
	t.Helper()
	handler, err := httpapi.Page(tiles, httpapi.APIs{})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestPageHeadersAndFiles(t *testing.T) {
	handler := page(t, "")
	for path, contentType := range map[string]string{
		"/tracking/":                    "text/html",
		"/tracking/app.js":              "text/javascript",
		"/tracking/icons.js":            "text/javascript",
		"/tracking/map.js":              "text/javascript",
		"/tracking/order.js":            "text/javascript",
		"/tracking/style.css":           "text/css",
		"/tracking/leaflet/leaflet.js":  "text/javascript",
		"/tracking/leaflet/leaflet.css": "text/css",
		"/tracking/leaflet/LICENSE":     "text/plain",
		"/tracking/fonts/geist.woff2":   "font/woff2",
	} {
		response := get(handler, path)
		header := response.Header()
		if response.Code != http.StatusOK || !strings.HasPrefix(header.Get("Content-Type"), contentType) {
			t.Errorf("%s: got %d, %s", path, response.Code, header.Get("Content-Type"))
		}
		if header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: got %v", path, header)
		}
		const policy = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; " +
			"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
		if got := header.Get("Content-Security-Policy"); got != policy {
			t.Errorf("%s: got policy %q", path, got)
		}
	}
	for _, path := range []string{"/tracking/leaflet/", "/tracking/nothing"} {
		if response := get(handler, path); response.Code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, response.Code)
		}
	}
}

func TestPageAllowsOnlyTheOriginOfTheTiles(t *testing.T) {
	response := get(page(t, "https://tiles.example.test:8443/a/{z}/{x}/{y}.png?key=public"), "/tracking/")
	policy := response.Header().Get("Content-Security-Policy")
	if want := "img-src 'self' data: https://tiles.example.test:8443;"; !strings.Contains(policy, want) {
		t.Errorf("got policy %q, want %q in it", policy, want)
	}
	want := `content="https://tiles.example.test:8443/a/{z}/{x}/{y}.png?key=public"`
	if body := response.Body.String(); !strings.Contains(body, want) {
		t.Errorf("the page does not have %s:\n%s", want, body)
	}
}

func TestPageRefusesAnInvalidTileURL(t *testing.T) {
	for _, tiles := range []string{
		"tile.openstreetmap.org/{z}", "data:image/png,x", "https://", "https://a b/{z}",
		"https://a;script-src/{z}", "https://user:password@example.test/{z}",
	} {
		if _, err := httpapi.Page(tiles, httpapi.APIs{}); err == nil {
			t.Errorf("%q was accepted", tiles)
		}
	}
	page(t, httpapi.DefaultMapTileURL)
}

func TestPageIsServedNextToTheStream(t *testing.T) {
	g := newGateway(t, httpapi.DefaultTiming)
	handler := httpapi.New(t.Context(), g.orders, nil, nil, nil, httpapi.DefaultTiming, page(t, ""))
	if response := get(handler, "/tracking/"); response.Code != http.StatusOK {
		t.Errorf("page: got %d", response.Code)
	}
	if response := get(handler, "/tracking"); response.Header().Get("Location") != "/tracking/" {
		t.Errorf("without the slash: got %d %v", response.Code, response.Header())
	}
}

func TestPageCallsOnlyItsAPIs(t *testing.T) {
	handler, err := httpapi.Page("", httpapi.APIs{Order: "https://order.example.test/", Restaurant: "http://localhost:8081"})
	if err != nil {
		t.Fatal(err)
	}
	response := get(handler, "/tracking/")
	policy := response.Header().Get("Content-Security-Policy")
	if want := "connect-src 'self' https://order.example.test http://localhost:8081;"; !strings.Contains(policy, want) {
		t.Errorf("got policy %q, want %q in it", policy, want)
	}
	for _, want := range []string{
		`name="order-api-url" content="https://order.example.test"`,
		`name="restaurant-api-url" content="http://localhost:8081"`,
	} {
		if body := response.Body.String(); !strings.Contains(body, want) {
			t.Errorf("the page does not have %s:\n%s", want, body)
		}
	}
	// One API is not enough to make an order.
	alone, err := httpapi.Page("", httpapi.APIs{Order: "https://order.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if policy := get(alone, "/tracking/").Header().Get("Content-Security-Policy"); !strings.Contains(policy, "connect-src 'self';") {
		t.Errorf("got policy %q", policy)
	}
	for _, base := range []string{"localhost:8080", "https://a;script-src", "https://user@example.test", "ws://example.test"} {
		if _, err := httpapi.Page("", httpapi.APIs{Order: base, Restaurant: base}); err == nil {
			t.Errorf("%q was accepted", base)
		}
	}
}
