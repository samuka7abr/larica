#!/bin/sh
# Measures the cluster of "make kind" without and with Istio in ambient mode,
# then tests it in strict mode. Called by make, which sets KIND and HELM.
set -eu

cd "$(dirname "$0")/.."
export KUBECONFIG="$PWD/bin/kind.kubeconfig"

istio=1.32.2
charts=${ISTIO_CHARTS:-oci://ghcr.io/istio/release/charts}
node=larica-control-plane
# Every namespace with a pod that talks to larica.
namespaces="larica strimzi envoy-gateway-system"
rate=${RATE:-10}
duration=${DURATION:-2m}
results="$PWD/bin/mesh"

kubectl() {
	docker exec -i "$node" kubectl --kubeconfig /etc/kubernetes/admin.conf "$@"
}

chart() {
	release=$1 chart=$2
	shift 2
	$HELM upgrade --install "$release" "$charts/$chart" --version "$istio" --namespace istio-system \
		--create-namespace --wait --timeout 5m --set global.hub=docker.io/istio \
		--set "global.tag=$istio" --set global.variant=distroless "$@"
}

install() {
	chart istio-base base
	chart istiod istiod --set profile=ambient
	chart istio-cni cni --set profile=ambient
	chart ztunnel ztunnel
	kubectl apply -f - <deploy/mesh/networkpolicy.yaml
}

# $1 is "ambient" to put the namespaces in the mesh, or empty to take them out.
# The pods are recreated, so that no connection keeps the way it had.
enroll() {
	for namespace in $namespaces; do
		if [ -n "$1" ]; then
			kubectl label namespace "$namespace" "istio.io/dataplane-mode=$1" --overwrite
		else
			kubectl label namespace "$namespace" istio.io/dataplane-mode-
		fi
	done
	for namespace in $namespaces; do
		kubectl --namespace "$namespace" delete pod --all --timeout 3m
	done
	until kubectl --namespace larica get pod --selector strimzi.io/name=larica-kafka --output name | grep -q .; do sleep 2; done
	kubectl --namespace larica wait pod --selector strimzi.io/name=larica-kafka --for condition=Ready --timeout 5m
	for namespace in $namespaces; do
		for workload in $(kubectl --namespace "$namespace" get deployment,statefulset --output name); do
			kubectl --namespace "$namespace" rollout status "$workload" --timeout 5m
		done
	done
}

load() {
	docker run --rm --network host --user "$(id -u)" -e JWT_SECRET -e K6_NO_USAGE_REPORT=true \
		-e BASE_URL=http://localhost:8080 -e "RATE=$rate" -e "DURATION=$1" \
		-v "$PWD/test/load:/scripts:ro" -v "$results:/results" \
		grafana/k6:2.4.0 run --quiet --summary-export "/results/$2.json" /scripts/orders.js
}

# CPU and memory of each container of Istio, from samples of the node.
istio_usage() {
	jq -rs '[.[].stats[] | .attributes.labels as $l | select($l["io.kubernetes.pod.namespace"] == "istio-system")
		| {name: {"discovery": "istiod", "istio-proxy": "ztunnel", "install-cni": "istio-cni"}[$l["io.kubernetes.container.name"]],
		   at: (.cpu.timestamp | tonumber), cpu: (.cpu.usageCoreNanoSeconds.value | tonumber),
		   memory: (.memory.workingSetBytes.value | tonumber)}]
		| group_by(.name)[] | sort_by(.at)
		| "| \(.[0].name) | \((.[-1].cpu - .[0].cpu) / (.[-1].at - .[0].at) * 1000 | round)m | \((map(.memory) | max) / 1048576 | round)Mi |"' "$1"
}

# $1 names the round. The warm-up hides the first requests after the restart.
measure() {
	load 30s "warmup-$1" >/dev/null 2>&1 || true
	while :; do
		docker exec "$node" crictl stats --output json
		sleep 2
	done >"$results/$1.stats" &
	sampler=$!
	status=ok
	load "$duration" "$1" || status=violated
	kill "$sampler"
	wait "$sampler" 2>/dev/null || true
	jq -r --arg round "$1" --arg status "$status" '.metrics
		| "| \($round) | \(."http_req_duration{name:create}"."p(95)" | . * 10 | round / 10) | \(.iterations.count) | \(.orders_delivered.count // 0) | \(.orders_unfinished.count // 0) | \($status) |"' \
		"$results/$1.json" >>"$results/orders.md"
}

report() {
	printf 'Istio %s, %s orders/s for %s, %s CPUs\n\n' "$istio" "$rate" "$duration" "$(nproc)"
	printf '| Round | p95 POST /orders (ms) | Orders | Delivered | Unfinished | Limits |\n| --- | --- | --- | --- | --- | --- |\n'
	cat "$results/orders.md"
	for file in "$results"/mesh-*.stats; do
		printf '\n%s\n\n| Component | CPU average | RAM peak |\n| --- | --- | --- |\n' "$(basename "$file" .stats)"
		istio_usage "$file"
	done
}

rm -rf "$results"
mkdir -p "$results"
# Without and with the mesh, twice, to see how much the machine varies by itself.
for round in 1 2; do
	[ "$round" = 1 ] || enroll ""
	measure "plain-$round"
	[ "$round" != 1 ] || install
	enroll ambient
	measure "mesh-$round"
done
report | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"

kubectl apply -f - <deploy/mesh/strict.yaml
go test -tags kind,mesh -count 1 -timeout 10m -v -run 'InTheMesh|OutsideTheMesh' ./test/e2e
