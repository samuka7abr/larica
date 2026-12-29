package cors_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/cors"
)

const page = "http://localhost:8082"

func call(t *testing.T, webOrigin, method, origin, requestMethod string) *httptest.ResponseRecorder {
	t.Helper()
	allow, err := cors.New(webOrigin)
	if err != nil {
		t.Fatal(err)
	}
	handler := allow(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	request := httptest.NewRequestWithContext(context.Background(), method, "/orders", nil)
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if requestMethod != "" {
		request.Header.Set("Access-Control-Request-Method", requestMethod)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestThePageCanCall(t *testing.T) {
	preflight := call(t, page, http.MethodOptions, page, http.MethodPost)
	header := preflight.Header()
	if preflight.Code != http.StatusNoContent {
		t.Errorf("preflight: got %d", preflight.Code)
	}
	for name, want := range map[string]string{
		"Access-Control-Allow-Origin":  page,
		"Access-Control-Allow-Methods": "GET, POST",
		"Access-Control-Allow-Headers": "Authorization, Content-Type, Idempotency-Key",
		"Vary":                         "Origin",
	} {
		if got := header.Get(name); got != want {
			t.Errorf("preflight %s: got %q, want %q", name, got, want)
		}
	}
	// The answer of the service, with the origin that may read it.
	answer := call(t, page, http.MethodPost, page, "")
	if answer.Code != http.StatusTeapot || answer.Header().Get("Access-Control-Allow-Origin") != page {
		t.Errorf("request: got %d %v", answer.Code, answer.Header())
	}
}

func TestAnotherOriginGetsNoCORSHeaders(t *testing.T) {
	for name, test := range map[string]struct{ webOrigin, origin string }{
		"another host":     {page, "https://evil.example.test"},
		"another port":     {page, "http://localhost:9999"},
		"a longer host":    {page, page + ".evil.example.test"},
		"the null origin":  {page, "null"},
		"no origin":        {page, ""},
		"CORS is disabled": {"", page},
	} {
		for _, method := range []string{http.MethodOptions, http.MethodPost} {
			response := call(t, test.webOrigin, method, test.origin, http.MethodPost)
			if response.Code != http.StatusTeapot {
				t.Errorf("%s, %s: the request did not reach the service: %d", name, method, response.Code)
			}
			for header := range response.Header() {
				if header != "Vary" {
					t.Errorf("%s, %s: got the header %s", name, method, header)
				}
			}
		}
	}
}

func TestAWebOriginThatIsNotAnOriginIsRefused(t *testing.T) {
	for _, origin := range []string{"*", "localhost:8082", page + "/", page + "/tracking", "http://user@localhost", "ftp://localhost", "http://"} {
		if _, err := cors.New(origin); err == nil {
			t.Errorf("%q was accepted", origin)
		}
	}
}
