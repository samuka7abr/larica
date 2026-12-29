package httpapi

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// DefaultMapTileURL is the server of OpenStreetMap, under its usage policy.
const DefaultMapTileURL = "https://tile.openstreetmap.org/{z}/{x}/{y}.png"

//go:embed page
var pageFiles embed.FS

// APIs are the ones that the page calls to make an order.
type APIs struct {
	Order      string
	Restaurant string
}

// PageOption adds to what the page does.
type PageOption func(*APIs)

// WithAPIs lets the page make orders, besides following them. With one of the
// URLs empty, it only follows.
func WithAPIs(apis APIs) PageOption {
	return func(set *APIs) { *set = apis }
}

// A host that cannot add anything to the Content-Security-Policy.
var tileHost = regexp.MustCompile(`^(\[[0-9a-fA-F:]+\]|[A-Za-z0-9.-]+)(:[0-9]+)?$`)

// Page serves the tracking page under /tracking/. The map has no background if
// mapTileURL is empty.
func Page(mapTileURL string, options ...PageOption) (http.Handler, error) {
	var apis APIs
	for _, option := range options {
		option(&apis)
	}
	images := "'self'"
	if mapTileURL != "" {
		tiles, err := origin(mapTileURL)
		if err != nil {
			return nil, fmt.Errorf("invalid map tile URL %q", mapTileURL)
		}
		// Leaflet uses a data: image to cancel the download of a tile.
		images += " data: " + tiles
	}
	connections := "'self'"
	if apis.Order == "" || apis.Restaurant == "" {
		apis = APIs{}
	}
	for _, base := range []*string{&apis.Order, &apis.Restaurant} {
		if *base == "" {
			continue
		}
		allowed, err := origin(*base)
		if err != nil {
			return nil, fmt.Errorf("invalid API URL %q", *base)
		}
		*base = strings.TrimSuffix(*base, "/")
		if !strings.Contains(connections+" ", " "+allowed+" ") {
			connections += " " + allowed
		}
	}
	policy := "default-src 'none'; script-src 'self'; style-src 'self'; img-src " + images +
		"; connect-src " + connections + "; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	files, err := fs.Sub(pageFiles, "page")
	if err != nil {
		return nil, fmt.Errorf("page files: %w", err)
	}
	index, err := template.ParseFS(files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("parse page: %w", err)
	}
	var rendered bytes.Buffer
	data := struct {
		MapTileURL string
		APIs       APIs
	}{mapTileURL, apis}
	if err := index.Execute(&rendered, data); err != nil {
		return nil, fmt.Errorf("render page: %w", err)
	}
	static := http.StripPrefix("/tracking/", http.FileServerFS(files))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache") // the files change with the binary
		switch {
		case r.URL.Path == "/tracking/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(rendered.Bytes()) // the client is gone, nothing to do
		case strings.HasSuffix(r.URL.Path, "/"):
			http.NotFound(w, r) // no listing of directories
		default:
			static.ServeHTTP(w, r)
		}
	}), nil
}

// origin returns the scheme and host of an HTTP URL, safe to write in the policy.
func origin(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || !tileHost.MatchString(u.Host) {
		return "", errors.New("not an HTTP URL")
	}
	return u.Scheme + "://" + u.Host, nil
}
