#!/bin/sh
# Runs larica in a disposable kind cluster. Called by make, which sets KIND and
# HELM. The cluster has its own kubeconfig, so that no other can be changed by
# mistake, and kubectl is the one inside the node.
set -eu

cd "$(dirname "$0")/.."
mkdir -p bin
export KUBECONFIG="$PWD/bin/kind.kubeconfig"

name=${KIND_NAME:-larica}
# An environment applied on top of the base one, with its own cluster.
overlay=${KIND_OVERLAY:-}
strimzi=1.4.0
# Restaurant first: Order asks it for the prices.
services="restaurant order payment delivery notification"
# No database. The simulator plays the drivers.
others="realtime simulator"
argocd=10.20.14
envoy_gateway=1.10.1
environment=deploy/environments/kind

kubectl() {
	docker exec -i "$name-control-plane" kubectl --kubeconfig /etc/kubernetes/admin.conf --namespace larica "$@"
}

install() {
	$HELM upgrade --install --namespace larica --create-namespace "$@"
}

# Secrets come from .env, which has random values. In a real environment they
# come from a secret manager.
secrets() {
	secret postgres
	for variable in POSTGRES_PASSWORD ORDER_DB_PASSWORD PAYMENT_DB_PASSWORD RESTAURANT_DB_PASSWORD DELIVERY_DB_PASSWORD NOTIFICATION_DB_PASSWORD; do
		printf '  %s: "%s"\n' "$variable" "$(printenv $variable)"
	done
	for service in $services; do
		password=$(printenv "$(echo "$service" | tr '[:lower:]' '[:upper:]')_DB_PASSWORD")
		secret "$service"
		printf '  DATABASE_URL: "postgres://%s:%s@postgres:5432/%s?sslmode=disable"\n' "$service" "$password" "$service"
		case $service in order | restaurant | delivery) printf '  JWT_SECRET: "%s"\n' "$JWT_SECRET" ;; esac
		[ "$service" != delivery ] || printf '  REDIS_URL: "redis://:%s@redis:6379"\n' "$REDIS_PASSWORD"
	done
	secret realtime
	printf '  JWT_SECRET: "%s"\n' "$JWT_SECRET"
	printf '  REDIS_URL: "redis://:%s@redis:6379"\n' "$REDIS_PASSWORD"
	secret simulator
	printf '  JWT_SECRET: "%s"\n' "$JWT_SECRET"
	secret redis
	printf '  REDISCLI_AUTH: "%s"\n' "$REDIS_PASSWORD"
	jwks
}

# The same key for the gateway, which reads it only from a ConfigMap.
jwks() {
	key=$(printf '%s' "$JWT_SECRET" | base64 | tr '+/' '-_' | tr -d '=\n')
	printf -- '---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: larica-jwks\ndata:\n'
	printf '  jwks: |\n    {"keys":[{"kty":"oct","alg":"HS256","k":"%s"}]}\n' "$key"
}

secret() {
	printf -- '---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\nstringData:\n' "$1"
}

# The values of a release: of the base environment and then of the overlay.
values() {
	for directory in "$environment" $overlay; do
		for file in "$@"; do
			[ ! -f "$directory/$file.yaml" ] || printf -- '--values %s ' "$directory/$file.yaml"
		done
	done
}

cluster() {
	$KIND get clusters | grep -qx "$name" ||
		$KIND create cluster --name "$name" --config "${overlay:-$environment}/cluster.yaml" --wait 2m
	$KIND export kubeconfig --name "$name"
}

up() {
	cluster

	# With two workers, keeps Postgres, Kafka and Redis on the first one: their
	# volumes are of the node, and the drain is of the other.
	second=""
	if [ -n "$overlay" ]; then
		second="$name-worker2"
		kubectl cordon "$second"
	fi

	$HELM upgrade --install strimzi oci://quay.io/strimzi-helm/strimzi-kafka-operator --version "$strimzi" \
		--namespace strimzi --create-namespace --values deploy/strimzi/values.yaml
	$HELM upgrade --install envoy-gateway oci://docker.io/envoyproxy/gateway-helm --version "$envoy_gateway" \
		--namespace envoy-gateway-system --create-namespace --wait --timeout 5m
	# shellcheck disable=SC2046
	install kafka deploy/kafka $(values kafka)
	secrets | kubectl apply -f -
	install postgres deploy/postgres

	# shellcheck disable=SC2086
	BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker compose build $services $others

	kubectl rollout status statefulset/postgres --timeout 3m
	kubectl wait kafka/larica --for condition=Ready --timeout 5m
	kubectl wait kafkatopic --all --for condition=Ready --timeout 1m

	kubectl apply -f - <"$environment/redis.yaml"
	if [ -n "$second" ]; then
		kubectl rollout status deployment/redis --timeout 2m
		kubectl uncordon "$second"
	fi
	for service in $services $others; do
		tag=$(load "$service")
		$HELM dependency build "charts/$service"
		files="services $service"
		# No second simulator: two would play the same drivers.
		[ "$service" = simulator ] || files="$files replicas"
		# shellcheck disable=SC2046,SC2086
		install "$service" "charts/$service" $(values $files) --set-string "common.image.tag=$tag"
	done
	# The proxy of the gateway has one replica, so with two workers it also goes to
	# the first one, which is not drained.
	[ -z "$second" ] || kubectl cordon "$second"
	# shellcheck disable=SC2046
	install gateway deploy/gateway $(values gateway)
	if [ -n "$second" ]; then
		gateway_ready
		kubectl uncordon "$second"
	fi
	[ -z "$overlay" ] || kubectl apply -f - <"$overlay/nodes.yaml"
	for service in redis $services $others; do
		kubectl rollout status "deployment/$service" --timeout 2m
	done
	gateway_ready
}

# Puts the image of a service in the cluster and prints its tag, which changes
# with the content, so only what changed is restarted.
load() {
	image="ghcr.io/samuka7abr/larica-$1"
	tag=$(docker image inspect --format '{{.Id}}' "larica-$1" | cut -d : -f 2 | cut -c 1-12)
	docker tag "larica-$1" "$image:$tag"
	$KIND load docker-image --name "$name" "$image:$tag" >&2
	echo "$tag"
}

# The other way to the same cluster: only Argo CD is installed by hand, and it
# brings the rest from Git, at REVISION.
gitops() {
	cluster
	for namespace in larica monitoring; do
		printf 'apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n' "$namespace" | kubectl apply -f -
	done
	# What the secret manager of a real environment would hold.
	secrets | kubectl apply -f -
	{
		secret grafana-admin
		printf '  admin-user: admin\n  admin-password: "%s"\n' "$GRAFANA_ADMIN_PASSWORD"
	} | kubectl --namespace monitoring apply -f -

	# Argo CD looks at Git every 15 s, and not every few minutes, so that the
	# test of a merge does not wait for long.
	# The Redis of Argo CD comes from Docker Hub: the registry that the chart
	# uses by default refused pulls from CI for too many requests.
	$HELM upgrade --install argocd argo-cd --repo https://argoproj.github.io/argo-helm --version "$argocd" \
		--namespace argocd --create-namespace --wait --timeout 5m \
		--set redis.image.repository=docker.io/library/redis \
		--set dex.enabled=false --set notifications.enabled=false --set applicationSet.replicas=0 \
		--set-string 'configs.cm.timeout\.reconciliation=15s' --set-string 'configs.cm.timeout\.reconciliation\.jitter=0s'

	started=$(date +%s)
	sed "s/\(targetRevision\|revision\): main$/\1: ${REVISION:-main}/" "$environment/root.yaml" | kubectl --namespace argocd apply -f -
	converge
	elapsed=$(($(date +%s) - started))
	echo "From an empty cluster to every application healthy: ${elapsed}s" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
	gateway_ready
}

gateway_ready() {
	kubectl wait gateway/larica --for condition=Programmed --timeout 5m
}

# Waits until the root application created the others and all are in sync and
# healthy.
converge() {
	deadline=$(($(date +%s) + 900))
	while :; do
		state=$(kubectl --namespace argocd get applications --output \
			jsonpath='{range .items[*]}{.metadata.name}={.status.sync.status}/{.status.health.status}{"\n"}{end}')
		pending=$(echo "$state" | grep -v '=Synced/Healthy$' || true)
		# The root is in sync only after all the others were created.
		if [ -z "$pending" ] && echo "$state" | grep -qx 'larica=Synced/Healthy'; then
			echo "$state"
			return
		fi
		if [ "$(date +%s)" -ge "$deadline" ]; then
			echo "not converged:" "$pending" >&2
			return 1
		fi
		echo "waiting for:" $pending
		sleep 10
	done
}

# Makes the cluster of "gitops" one where the scenarios of "make e2e" can run:
# with the images of this code and with what they read from outside. REVISION
# only says what Argo CD installs: the images that CI published for main are
# replaced here.
open() {
	# The scenarios change the services by hand, so Argo CD stops putting back
	# what they change. The root goes first: it would give the others their
	# automatic sync back.
	children=$(kubectl --namespace argocd get applications --output name | grep -v '/larica$')
	for application in application/larica $children; do
		kubectl --namespace argocd patch "$application" --type merge --patch '{"spec":{"syncPolicy":{"automated":null}}}'
	done
	docker exec -i "$name-control-plane" kubectl --kubeconfig /etc/kubernetes/admin.conf apply -f - <"$overlay/nodes.yaml"
	kubectl patch kafka larica --type json --patch "$(cat "$overlay/kafka.json")"
	kubectl wait kafka/larica --for 'jsonpath={.status.listeners[?(@.name=="node")].name}=node' --timeout 5m

	# shellcheck disable=SC2086
	BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker compose build $services $others
	for service in $services $others; do
		tag=$(load "$service")
		kubectl set image "deployment/$service" "$service=ghcr.io/samuka7abr/larica-$service:$tag"
	done
	for service in $services $others; do
		kubectl rollout status "deployment/$service" --timeout 3m
	done
}

gitops_e2e() {
	go test -tags kind,gitops -count 1 -timeout 15m -v -run 'TestGitOps|TestOrderIsDelivered|Gateway|Reachable' ./test/e2e
}

e2e() {
	go test -tags kind -count 1 -timeout 15m -v ./test/e2e
}

logs() {
	kubectl get pods,kafka,kafkatopic --all-namespaces -o wide || true
	kubectl get applications --namespace argocd --output yaml || true
	kubectl get events --all-namespaces --sort-by .lastTimestamp || true
	for pod in $(kubectl get pods -o name); do
		echo "== $pod"
		kubectl logs "$pod" --all-containers --tail 200 || true
		kubectl logs "$pod" --all-containers --tail 50 --previous 2>/dev/null || true
	done
	kubectl logs --namespace strimzi deployment/strimzi-cluster-operator --tail 100 || true
}

down() {
	$KIND delete cluster --name "$name"
}

case $1 in
gitops-e2e) gitops_e2e ;;
*) "$1" ;;
esac
