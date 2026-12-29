#!/bin/sh
# Runs larica in a disposable kind cluster. Called by make, which sets KIND and
# HELM. The cluster has its own kubeconfig, so that no other can be changed by
# mistake, and kubectl is the one inside the node.
set -eu

cd "$(dirname "$0")/.."
mkdir -p bin
export KUBECONFIG="$PWD/bin/kind.kubeconfig"

name=larica
strimzi=1.4.0
services="order payment restaurant delivery"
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
	for variable in POSTGRES_PASSWORD ORDER_DB_PASSWORD PAYMENT_DB_PASSWORD RESTAURANT_DB_PASSWORD DELIVERY_DB_PASSWORD; do
		printf '  %s: "%s"\n' "$variable" "$(printenv $variable)"
	done
	for service in $services; do
		password=$(printenv "$(echo "$service" | tr '[:lower:]' '[:upper:]')_DB_PASSWORD")
		secret "$service"
		printf '  DATABASE_URL: "postgres://%s:%s@postgres:5432/%s?sslmode=disable"\n' "$service" "$password" "$service"
		[ "$service" != order ] || printf '  JWT_SECRET: "%s"\n' "$JWT_SECRET"
	done
}

secret() {
	printf -- '---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\nstringData:\n' "$1"
}

up() {
	$KIND get clusters | grep -qx "$name" ||
		$KIND create cluster --name "$name" --config "$environment/cluster.yaml" --wait 2m
	$KIND export kubeconfig --name "$name"

	$HELM upgrade --install strimzi oci://quay.io/strimzi-helm/strimzi-kafka-operator --version "$strimzi" \
		--namespace strimzi --create-namespace --values deploy/strimzi/values.yaml
	install kafka deploy/kafka --values "$environment/kafka.yaml"
	secrets | kubectl apply -f -
	install postgres deploy/postgres

	# shellcheck disable=SC2086
	BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker compose build $services

	kubectl rollout status statefulset/postgres --timeout 3m
	kubectl wait kafka/larica --for condition=Ready --timeout 5m
	kubectl wait kafkatopic --all --for condition=Ready --timeout 1m

	for service in $services; do
		# The tag changes with the content, so only what changed is restarted.
		image="ghcr.io/samuka7abr/larica-$service"
		tag=$(docker image inspect --format '{{.Id}}' "larica-$service" | cut -d : -f 2 | cut -c 1-12)
		docker tag "larica-$service" "$image:$tag"
		$KIND load docker-image --name "$name" "$image:$tag"
		$HELM dependency build "charts/$service"
		install "$service" "charts/$service" --values "$environment/services.yaml" --set-string "common.image.tag=$tag"
	done
	kubectl apply -f - <"$environment/api.yaml"
	for service in $services; do
		kubectl rollout status "deployment/$service" --timeout 2m
	done
}

e2e() {
	go test -tags kind -count 1 -timeout 15m -v ./test/e2e
}

logs() {
	kubectl get pods,kafka,kafkatopic --all-namespaces -o wide || true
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

"$1"
