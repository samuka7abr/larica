//go:build e2e

package e2e_test

import (
	"fmt"
	"net/url"
	"slices"
	"testing"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

// tempo is reached through Grafana, as whoever looks at a trace does: it has
// no port of its own, and this also proves that anonymous viewers can read it.
const tempo = grafana + "/api/datasources/proxy/uid/tempo"

// An order can be found by its ID, and is one trace across the four services.
func TestOrderIsOneTrace(t *testing.T) {
	ids := createOrders(t, 1)
	if got := waitFinal(t, patience, ids); got["delivered"] != 1 {
		t.Fatalf("got %v", got)
	}
	query := url.QueryEscape(fmt.Sprintf(`{ span.order_id = %q }`, ids[0]))

	// The services send their spans in the background, a few seconds later.
	testenv.Eventually(t, patience, func() error {
		var found struct{ Traces []struct{ TraceID string } }
		if err := getJSON(t, tempo+"/api/search?q="+query, &found); err != nil {
			return err
		}
		if len(found.Traces) != 1 {
			return fmt.Errorf("got %d traces of order %s, want 1", len(found.Traces), ids[0])
		}
		services, err := traceServices(t, found.Traces[0].TraceID)
		if err != nil {
			return err
		}
		for _, want := range []string{"order", "payment", "restaurant", "delivery", "notification"} {
			if !slices.Contains(services, want) {
				return fmt.Errorf("trace has spans of %v, none of %s", services, want)
			}
		}
		return nil
	})
}

// traceServices returns the services with spans in the trace.
func traceServices(t *testing.T, traceID string) ([]string, error) {
	t.Helper()
	var answer struct {
		Trace struct {
			ResourceSpans []struct {
				Resource struct {
					Attributes []struct {
						Key   string
						Value struct{ StringValue string }
					}
				}
			}
		}
	}
	if err := getJSON(t, tempo+"/api/v2/traces/"+traceID, &answer); err != nil {
		return nil, err
	}
	var services []string
	for _, spans := range answer.Trace.ResourceSpans {
		for _, attribute := range spans.Resource.Attributes {
			if attribute.Key == "service.name" {
				services = append(services, attribute.Value.StringValue)
			}
		}
	}
	return services, nil
}
