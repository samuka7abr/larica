//go:build charts

package charts_test

import (
	"path/filepath"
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
				Path struct{ Type, Value string }
			}
			BackendRefs []struct {
				Name string
				Port int
			} `yaml:"backendRefs"`
		}
		TargetRefs []struct{ Kind, Name string } `yaml:"targetRefs"`
		JWT        struct {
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

// Only the API of order is routed: what else listens on its port, or on the one
// of the metrics, has no way in.
func TestGatewayRoutesOnlyTheOrders(t *testing.T) {
	routes := gatewayObjects(t, "HTTPRoute")
	if len(routes) != 1 || len(routes[0].Spec.Rules) != 1 {
		t.Fatalf("got %+v, want one route with one rule", routes)
	}
	rule := routes[0].Spec.Rules[0]
	if len(rule.Matches) != 1 || rule.Matches[0].Path.Type != "PathPrefix" || rule.Matches[0].Path.Value != "/orders" {
		t.Errorf("matches %+v, want only the prefix /orders", rule.Matches)
	}
	if len(rule.BackendRefs) != 1 || rule.BackendRefs[0].Name != "order" || rule.BackendRefs[0].Port != 8080 {
		t.Errorf("goes to %+v, want order:8080", rule.BackendRefs)
	}
}

func TestEveryRouteRequiresATokenOfACustomer(t *testing.T) {
	protected := map[string]bool{}
	for _, policy := range gatewayObjects(t, "SecurityPolicy") {
		jwt := policy.Spec.JWT
		if jwt.Optional || len(jwt.Providers) != 1 {
			t.Fatalf("%s: %+v, want a token to be required, of one provider", policy.Metadata.Name, jwt)
		}
		if p := jwt.Providers[0]; p.Issuer != "larica-dev" || !slices.Equal(p.Audiences, []string{string(auth.Customer)}) {
			t.Errorf("%s accepts %+v", policy.Metadata.Name, p)
		}
		for _, target := range policy.Spec.TargetRefs {
			protected[target.Kind+"/"+target.Name] = true
		}
	}
	for _, route := range gatewayObjects(t, "HTTPRoute") {
		if !protected["HTTPRoute/"+route.Metadata.Name] {
			t.Errorf("the route %s is open", route.Metadata.Name)
		}
	}
}
