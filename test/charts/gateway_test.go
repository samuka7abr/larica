//go:build charts

package charts_test

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/auth"
)

type gatewayObject struct {
	Kind     string
	Metadata struct{ Name string }
	Spec     struct {
		Rules []struct {
			Matches []struct {
				Method any // a verb of HTTP, or the service and method of gRPC
				Path   struct{ Type, Value string }
			}
			Timeouts    struct{ Request string }
			BackendRefs []struct {
				Name string
				Port int
			} `yaml:"backendRefs"`
		}
		TargetRefs []struct{ Kind, Name string } `yaml:"targetRefs"`
		Timeout    struct {
			HTTP struct {
				RequestTimeout string `yaml:"requestTimeout"`
			} `yaml:"http"`
		}
		JWT struct {
			Optional  bool
			Providers []struct {
				Issuer    string
				Audiences []string
			}
		}
	}
}

func gatewayObjects(t *testing.T, kind string) []gatewayObject {
	t.Helper()
	all := documents[gatewayObject](t, "deploy/gateway", "--values", filepath.Join(root, "deploy/environments/kind/gateway.yaml"))
	return slices.DeleteFunc(all, func(o gatewayObject) bool { return o.Kind != kind })
}

// The routes of the gateway: what each one matches, where it goes and whose
// token it requires, empty for the public menus.
var wantRoutes = map[string]struct {
	matches  []string
	backend  string
	audience auth.Audience
}{
	"order":           {[]string{" PathPrefix /orders"}, "order:8080", auth.Customer},
	"restaurant":      {[]string{" PathPrefix /restaurants"}, "restaurant:8080", auth.Restaurant},
	"restaurant-menu": {[]string{"GET Exact /restaurants", "GET RegularExpression /restaurants/[a-z0-9-]+/menu"}, "restaurant:8080", ""},
	// The page is public: the token of the link is in its fragment.
	"tracking-page": {[]string{"GET PathPrefix /tracking"}, "realtime:8080", ""},
	"tracking":      {[]string{"GET PathPrefix /tracking/orders"}, "realtime:8080", auth.Customer},
}

// Only the APIs are routed: what else listens on their ports, or on the one
// of the metrics, has no way in.
func TestGatewayRoutesOnlyTheAPIs(t *testing.T) {
	routes := gatewayObjects(t, "HTTPRoute")
	if len(routes) != len(wantRoutes) {
		t.Fatalf("got %d routes, want %d", len(routes), len(wantRoutes))
	}
	for _, route := range routes {
		want, known := wantRoutes[route.Metadata.Name]
		if !known || len(route.Spec.Rules) != 1 {
			t.Fatalf("unexpected route %+v", route)
		}
		rule := route.Spec.Rules[0]
		var matches []string
		for _, m := range rule.Matches {
			method, _ := m.Method.(string)
			matches = append(matches, method+" "+m.Path.Type+" "+m.Path.Value)
		}
		if !slices.Equal(matches, want.matches) {
			t.Errorf("%s matches %q, want %q", route.Metadata.Name, matches, want.matches)
		}
		if len(rule.BackendRefs) != 1 || fmt.Sprintf("%s:%d", rule.BackendRefs[0].Name, rule.BackendRefs[0].Port) != want.backend {
			t.Errorf("%s goes to %+v, want %s", route.Metadata.Name, rule.BackendRefs, want.backend)
		}
	}
}

func TestEveryRouteButTheMenusRequiresAToken(t *testing.T) {
	audiences := map[string]auth.Audience{}
	for _, policy := range gatewayObjects(t, "SecurityPolicy") {
		jwt := policy.Spec.JWT
		if jwt.Optional || len(jwt.Providers) != 1 {
			t.Fatalf("%s: %+v, want a token to be required, of one provider", policy.Metadata.Name, jwt)
		}
		p := jwt.Providers[0]
		if p.Issuer != "larica-dev" || len(p.Audiences) != 1 {
			t.Fatalf("%s accepts %+v", policy.Metadata.Name, p)
		}
		for _, target := range policy.Spec.TargetRefs {
			audiences[target.Name] = auth.Audience(p.Audiences[0])
		}
	}
	for _, route := range gatewayObjects(t, "HTTPRoute") {
		name := route.Metadata.Name
		if got, want := audiences[name], wantRoutes[name].audience; got != want {
			t.Errorf("the route %s requires a token of %q, want %q", name, got, want)
		}
	}
	if got := audiences["delivery"]; got != auth.Driver {
		t.Errorf("the route of the drivers requires a token of %q, want %q", got, auth.Driver)
	}
}

func TestGatewayRoutesTheDrivers(t *testing.T) {
	routes := gatewayObjects(t, "GRPCRoute")
	if len(routes) != 1 || len(routes[0].Spec.Rules) != 1 {
		t.Fatalf("got %+v, want one gRPC route", routes)
	}
	rule := routes[0].Spec.Rules[0]
	want := map[string]any{"service": "larica.delivery.v1.DriverService"}
	if len(rule.Matches) != 1 || !reflect.DeepEqual(rule.Matches[0].Method, want) {
		t.Errorf("matches %+v, want only the service of the drivers", rule.Matches)
	}
	if len(rule.BackendRefs) != 1 || rule.BackendRefs[0].Name != "delivery" || rule.BackendRefs[0].Port != 9090 {
		t.Errorf("goes to %+v, want delivery:9090", rule.BackendRefs)
	}
}

// The streams of a customer and of a driver last as long as the order and the
// shift, far beyond the limit that Envoy gives to a request.
func TestGatewayDoesNotLimitTheStreams(t *testing.T) {
	for _, route := range gatewayObjects(t, "HTTPRoute") {
		if route.Metadata.Name == "tracking" && route.Spec.Rules[0].Timeouts.Request != "0s" {
			t.Errorf("the stream has a limit of %q", route.Spec.Rules[0].Timeouts.Request)
		}
	}
	for _, policy := range gatewayObjects(t, "BackendTrafficPolicy") {
		targets := policy.Spec.TargetRefs
		if len(targets) == 1 && targets[0].Name == "delivery" && policy.Spec.Timeout.HTTP.RequestTimeout == "0s" {
			return
		}
	}
	t.Error("the stream of the drivers has the default limit")
}
