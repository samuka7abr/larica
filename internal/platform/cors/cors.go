// Package cors lets the web page, served from another origin, call an API.
package cors

import (
	"fmt"
	"net/http"
	"net/url"
)

// New returns a middleware that lets the pages of origin call the API. Nothing
// changes if origin is empty. Any other origin gets no CORS header, so its
// browser keeps the answers from it.
func New(origin string) (func(http.Handler) http.Handler, error) {
	if origin == "" {
		return func(next http.Handler) http.Handler { return next }, nil
	}
	// The browser sends only scheme, host and port, and they are compared as text.
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Scheme+"://"+u.Host != origin {
		return nil, fmt.Errorf("invalid web origin %q: want scheme://host[:port]", origin)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := w.Header()
			header.Add("Vary", "Origin")
			if r.Header.Get("Origin") != origin {
				next.ServeHTTP(w, r)
				return
			}
			header.Set("Access-Control-Allow-Origin", origin)
			if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
				next.ServeHTTP(w, r)
				return
			}
			// The preflight: the service has no route for OPTIONS.
			header.Set("Access-Control-Allow-Methods", "GET, POST")
			header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key")
			header.Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
		})
	}, nil
}
