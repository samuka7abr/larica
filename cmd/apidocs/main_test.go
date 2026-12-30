package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEachPathGoesToItsService(t *testing.T) {
	serve := func(name string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, name+" "+r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	handler, err := newHandler(serve("order"), serve("restaurant"), serve("tracking"))
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct{ method, path, want string }{
		{http.MethodPost, "/orders", "order POST /orders Bearer t"},
		{http.MethodGet, "/orders/1", "order GET /orders/1 Bearer t"},
		{http.MethodGet, "/restaurants", "restaurant GET /restaurants Bearer t"},
		{http.MethodGet, "/restaurants/a/orders?status=pending", "restaurant GET /restaurants/a/orders?status=pending Bearer t"},
		{http.MethodGet, "/tracking/orders/1", "tracking GET /tracking/orders/1 Bearer t"},
		{http.MethodGet, "/", "swagger-ui"},
		{http.MethodGet, "/openapi.yaml", "openapi: 3.0.3"},
	} {
		request := httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil)
		request.Header.Set("Authorization", "Bearer t")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if body := response.Body.String(); response.Code != http.StatusOK || !strings.Contains(body, tt.want) {
			t.Errorf("%s %s: got %d %.200q, want %q", tt.method, tt.path, response.Code, body, tt.want)
		}
	}
}
