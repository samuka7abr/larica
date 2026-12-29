package httpapi

import (
	"bytes"
	"embed"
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

// A host that cannot add anything to the Content-Security-Policy.
var tileHost = regexp.MustCompile(`^(\[[0-9a-fA-F:]+\]|[A-Za-z0-9.-]+)(:[0-9]+)?$`)

// Page serves the tracking page under /tracking/. The map has no background if
// mapTileURL is empty.
func Page(mapTileURL string) (http.Handler, error) {
	images := "'self'"
	if mapTileURL != "" {
		tiles, err := url.Parse(mapTileURL)
		if err != nil || (tiles.Scheme != "https" && tiles.Scheme != "http") || tiles.User != nil || !tileHost.MatchString(tiles.Host) {
			return nil, fmt.Errorf("invalid map tile URL %q", mapTileURL)
		}
		// Leaflet uses a data: image to cancel the download of a tile.
		images += " data: " + tiles.Scheme + "://" + tiles.Host
	}
	policy := "default-src 'none'; script-src 'self'; style-src 'self'; img-src " + images +
		"; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	files, err := fs.Sub(pageFiles, "page")
	if err != nil {
		return nil, fmt.Errorf("page files: %w", err)
	}
	index, err := template.ParseFS(files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("parse page: %w", err)
	}
	var rendered bytes.Buffer
	if err := index.Execute(&rendered, mapTileURL); err != nil {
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
