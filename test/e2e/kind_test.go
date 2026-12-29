//go:build kind

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const node = "larica-control-plane"

func run(t *testing.T, name string, arguments ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), name, arguments...)
	command.Dir = "../.."
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, arguments, err, stderr.String())
	}
	return string(output)
}

func kubectl(t *testing.T, arguments ...string) string {
	t.Helper()
	return run(t, "docker", append([]string{"exec", node, "kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf"}, arguments...)...)
}

type pod struct {
	Metadata struct{ Name, Namespace string }
	Spec     struct {
		Containers []struct {
			Name      string
			Resources struct{ Requests, Limits map[string]string }
		}
	}
	Status struct {
		Conditions        []struct{ Type, Status string }
		ContainerStatuses []struct {
			Name         string
			RestartCount int
		}
	}
}

func pods(t *testing.T, arguments ...string) []pod {
	t.Helper()
	var list struct{ Items []pod }
	output := kubectl(t, append([]string{"get", "pods", "--output", "json"}, arguments...)...)
	if err := json.Unmarshal([]byte(output), &list); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

// slowPayments makes each charge take a while until the end of the test, so
// that there are orders at every step of the saga.
func slowPayments(t *testing.T) {
	t.Helper()
	helm := strings.Fields(os.Getenv("HELM"))
	release := func(arguments ...string) {
		arguments = slices.Concat(helm[1:], arguments, []string{"--namespace", "larica", "--wait"})
		command := exec.Command(helm[0], arguments...) //nolint:noctx // also runs after the test
		command.Dir = "../.."
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("helm %v: %v\n%s", arguments, err, output)
		}
	}
	release("upgrade", "payment", "charts/payment", "--reuse-values", "--set", "common.env.PAYMENT_LATENCY=1s")
	t.Cleanup(func() { release("rollback", "payment") })
	// Helm returns when the new pod is ready. The old one may still be
	// charging, without the latency, until it is gone.
	testenv.Eventually(t, patience, func() error {
		if got := len(pods(t, "--namespace", "larica", "--selector", "app.kubernetes.io/name=payment")); got != 1 {
			return fmt.Errorf("%d pods of payment", got)
		}
		return nil
	})
}

// replacePod deletes the pod of a service without waiting for it to stop, and
// returns when another one took its place.
func replacePod(t *testing.T, service string) {
	t.Helper()
	selector := []string{"--namespace", "larica", "--selector", "app.kubernetes.io/name=" + service}
	deleted := pods(t, selector...)[0].Metadata.Name
	kubectl(t, "delete", "pod", deleted, "--namespace", "larica", "--force", "--grace-period", "0")
	testenv.Eventually(t, patience, func() error {
		for _, p := range pods(t, selector...) {
			for _, condition := range p.Status.Conditions {
				if p.Metadata.Name != deleted && condition.Type == "Ready" && condition.Status == "True" {
					return nil
				}
			}
		}
		return fmt.Errorf("no other pod of %s is ready", service)
	})
	testenv.Eventually(t, patience, func() error { // the way to the pod may take longer
		valid := token(t, os.Getenv("JWT_SECRET"), auth.Customer, time.Now())
		if status, body := call(t, "/orders/"+uuid.NewString(), valid); status >= http.StatusInternalServerError {
			return fmt.Errorf("got %d %s", status, body)
		}
		return nil
	})
}

func TestOrderIsDeliveredInTheCluster(t *testing.T) {
	ids := createOrders(t, 5)
	if got := waitFinal(t, patience, ids); got["delivered"] != 5 {
		t.Fatalf("got %v", got)
	}
}

// usage of a container: the average and the highest CPU, in cores, and the
// highest memory, in MiB.
type usage struct{ cpu, peakCPU, memory float64 }

// highestReplica keeps, for each container, the highest values of its replicas,
// because the limits are per replica.
func highestReplica(replicas map[string]usage) map[string]usage {
	highest := map[string]usage{}
	for key, u := range replicas {
		name, _, _ := strings.Cut(key, "@")
		h := highest[name]
		highest[name] = usage{max(h.cpu, u.cpu), max(h.peakCPU, u.peakCPU), max(h.memory, u.memory)}
	}
	return highest
}

// watchUsage samples the containers of the platform until stop is called.
func watchUsage(t *testing.T) (stop func() map[string]usage) {
	t.Helper()
	type number struct {
		Value float64 `json:",string"`
	}
	type sample struct {
		Attributes struct{ Labels map[string]string }
		CPU        struct {
			Timestamp            float64 `json:",string"`
			UsageCoreNanoSeconds number
		}
		Memory struct{ WorkingSetBytes number }
	}
	cores := func(from, to sample) float64 {
		return (to.CPU.UsageCoreNanoSeconds.Value - from.CPU.UsageCoreNanoSeconds.Value) / (to.CPU.Timestamp - from.CPU.Timestamp)
	}
	read := func() (samples map[string]sample, err error) {
		output, err := exec.CommandContext(t.Context(), "docker", "exec", node, "crictl", "stats", "--output", "json").Output()
		if err != nil {
			return nil, err
		}
		var all struct{ Stats []sample }
		samples = map[string]sample{}
		err = json.Unmarshal(output, &all)
		for _, s := range all.Stats {
			switch labels := s.Attributes.Labels; labels["io.kubernetes.pod.namespace"] {
			case "larica", "strimzi":
				// Replicas are sampled apart, as container@pod.
				samples[labels["io.kubernetes.container.name"]+"@"+labels["io.kubernetes.pod.name"]] = s
			}
		}
		return samples, err
	}

	stopping, result := make(chan struct{}), make(chan map[string]usage)
	go func() {
		measured := map[string]usage{}
		first, previous := map[string]sample{}, map[string]sample{}
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			samples, err := read()
			if err != nil {
				t.Errorf("crictl stats: %v", err)
			}
			for name, s := range samples {
				u := measured[name]
				u.memory = max(u.memory, s.Memory.WorkingSetBytes.Value/(1<<20))
				if before, ok := previous[name]; !ok {
					first[name] = s
				} else if s.CPU.Timestamp > before.CPU.Timestamp {
					u.cpu, u.peakCPU = cores(first[name], s), max(u.peakCPU, cores(before, s))
				}
				measured[name], previous[name] = u, s
			}
			select {
			case <-tick.C:
			case <-stopping:
				result <- highestReplica(measured)
				return
			}
		}
	}()
	return func() map[string]usage { close(stopping); return <-result }
}

// The table in docs/PLATAFORMA.md comes from the log of this test.
func TestUsageFitsInTheLimits(t *testing.T) {
	stop := watchUsage(t)
	select {
	case <-time.After(20 * time.Second): // the window that is measured
	case <-t.Context().Done():
	}
	idle := stop()

	stop = watchUsage(t)
	started := time.Now()
	ids := createOrders(t, 2000)
	created := time.Since(started)
	waitFinal(t, 5*time.Minute, ids)
	t.Logf("%d orders created in %s and finished in %s", len(ids), created, time.Since(started))
	loaded := stop()

	limits := map[string]float64{}
	for _, p := range pods(t, "--namespace", "larica") {
		for _, c := range p.Spec.Containers {
			limit := c.Resources.Limits["memory"]
			n, _ := strconv.ParseFloat(strings.TrimRight(limit, "MGi"), 64)
			if strings.HasSuffix(limit, "Gi") {
				n *= 1024
			}
			limits[c.Name] = n
		}
		for _, status := range p.Status.ContainerStatuses {
			if status.RestartCount > 0 {
				t.Errorf("%s restarted %d times", status.Name, status.RestartCount)
			}
		}
	}
	table := "| Container | CPU idle | CPU peak | RAM idle | RAM peak |\n| --- | --- | --- | --- | --- |\n"
	for _, name := range slices.Sorted(maps.Keys(loaded)) {
		table += fmt.Sprintf("| %s | %.0fm | %.0fm | %.0fMi | %.0fMi |\n",
			name, idle[name].cpu*1000, loaded[name].peakCPU*1000, idle[name].memory, loaded[name].memory)
	}
	t.Log("\n" + table)
	for name, limit := range limits {
		if got := loaded[name]; got.memory == 0 || got.peakCPU == 0 || got.memory > 0.8*limit {
			t.Errorf("%s: measured %+v, want up to 80%% of %.0fMi", name, got, limit)
		}
	}
}

func TestNoOrderIsStuckAfterAPodRestarts(t *testing.T) {
	slowPayments(t)
	for _, service := range []string{"payment", "order"} {
		t.Run(service, func(t *testing.T) {
			ids := createOrders(t, 20)
			// Payments of different partitions finish in any order, so no
			// order in particular is paid first or left for last.
			waiting := 0
			testenv.Eventually(t, patience, func() error {
				waiting = 0
				for _, id := range ids {
					if _, status := request(t, http.MethodGet, "/orders/"+id, ""); status == "pending_payment" {
						waiting++
					}
				}
				if waiting == len(ids) {
					return fmt.Errorf("none of the %d orders is paid yet", len(ids))
				}
				return nil
			})
			if waiting < len(ids)/2 {
				t.Fatalf("only %d of %d orders wait for payment, so this is not the middle of the saga", waiting, len(ids))
			}
			started := time.Now()
			replacePod(t, service)
			t.Logf("orders by status: %v, %s after the restart", waitFinal(t, 5*time.Minute, ids), time.Since(started))
		})
	}
}

// The two replicas of Delivery and of realtime share the drivers, the positions
// and the events, so an order is followed whichever of them answers.
func TestOrderIsTrackedInTheCluster(t *testing.T) {
	for _, service := range []string{"delivery", "realtime"} {
		if got := len(pods(t, "--namespace", "larica", "--selector", "app.kubernetes.io/name="+service)); got != 2 {
			t.Fatalf("got %d pods of %s, want 2", got, service)
		}
	}
	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"), auth.Customer, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(customer, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	id := createOrders(t, 1)[0]
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	var response *http.Response
	testenv.Eventually(t, patience, func() error { // realtime may not know the order yet
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:8082/tracking/orders/"+id, nil)
		if err != nil {
			return err
		}
		r.Header.Set("Authorization", "Bearer "+token)
		if response, err = http.DefaultClient.Do(r); err != nil { //nolint:bodyclose // closed below
			return err
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			return fmt.Errorf("got %s", response.Status)
		}
		return nil
	})
	defer func() { _ = response.Body.Close() }()
	stream, err := io.ReadAll(response.Body) // ends with the order
	if err != nil {
		t.Fatalf("read the stream: %v\n%s", err, stream)
	}
	for _, want := range []string{"event: location\n", "id: delivered\n"} {
		if !strings.Contains(string(stream), want) {
			t.Errorf("no %q in the stream:\n%s", want, stream)
		}
	}
}
