// Command apidocs serves a page to read and try the HTTP APIs of the local
// environment. It sends each path to its service, so that the browser calls
// only one origin and no service needs CORS for it. See "make api".
package main

import (
	"cmp"
	"context"
	_ "embed"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"

	"github.com/samuka7abr/larica/api"
	"github.com/samuka7abr/larica/internal/platform/service"
)

//go:embed index.html
var page []byte

func main() {
	service.Main("apidocs", func(ctx context.Context, _ func()) error {
		// Only this machine: the page passes on whatever token it is given.
		address := cmp.Or(os.Getenv("HTTP_ADDR"), "127.0.0.1:8083")
		handler, err := newHandler(
			cmp.Or(os.Getenv("ORDER_API_URL"), "http://localhost:8080"),
			cmp.Or(os.Getenv("RESTAURANT_API_URL"), "http://localhost:8081"),
			cmp.Or(os.Getenv("TRACKING_API_URL"), "http://localhost:8082"),
		)
		if err != nil {
			return err
		}
		return service.ServeHTTP(ctx, address, handler, func() {
			slog.InfoContext(ctx, "open http://"+address) //nolint:gosec // set by whoever runs it
		})
	})
}

func newHandler(orders, restaurants, tracking string) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page) // the client is gone, nothing to do
	})
	mux.HandleFunc("/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(api.Spec) // same
	})
	for prefix, address := range map[string]string{"/orders": orders, "/restaurants": restaurants, "/tracking": tracking} {
		target, err := url.Parse(address)
		if err != nil {
			return nil, err
		}
		proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }}
		mux.Handle(prefix, proxy)
		mux.Handle(prefix+"/", proxy)
	}
	return mux, nil
}
