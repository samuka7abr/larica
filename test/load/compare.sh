#!/bin/sh
# Measures the latency of this checkout against another commit, on the same
# machine and with the same load, and fails if it got worse. Stop "make up"
# before: it needs the same ports. See "make load-compare".
set -eu

base=${1:?usage: compare.sh <git ref of the base>}
rounds=${ROUNDS:-2}
head=$(git rev-parse --show-toplevel)
work=$(mktemp -d)
mkdir "$work/results"

# Its own project, so that the data of "make up" is left alone.
export COMPOSE_PROJECT_NAME=larica-compare
export COMPOSE_FILE="${COMPOSE_FILE:-compose.yaml}"

git -C "$head" worktree add --quiet --detach "$work/base" "$base"
# Both sides get the load of this checkout.
cp "$head/test/load/compose.yaml" "$head/test/load/orders.js" "$work/base/test/load/"

cleanup() {
	(cd "$head" && docker compose down --volumes >/dev/null 2>&1) || true
	git -C "$head" worktree remove --force "$work/base" || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# measure <checkout> <name of the summary>
measure() (
	cd "$1"
	./scripts/env.sh
	OTEL_EXPORTER_OTLP_ENDPOINT='' SIM_DRIVERS=200 docker compose up --build --detach --wait --quiet-pull
	for run in warmup measured; do
		duration=60s
		output=$2
		if [ "$run" = warmup ]; then
			duration=10s
			output=warmup
		fi
		status=0
		docker compose -f compose.yaml -f test/load/compose.yaml run --rm --no-deps \
			--user "$(id -u):$(id -g)" --volume "$work/results:/results" \
			--env RATE=10 --env DURATION="$duration" \
			k6 run --quiet --summary-export "/results/$output.json" /scripts/orders.js || status=$?
		# 99 is a limit of orders.js: an error, an order without an end or a
		# p95 above the goal of the PRD. It fails the change, not the base.
		if [ "$status" -ne 0 ] && { [ "$status" -ne 99 ] || [ "${2%-*}" = head ]; }; then
			echo "the load failed on $2 with status $status" >&2
			docker compose logs --tail 50 >&2
			exit "$status"
		fi
	done
	docker compose down --volumes
)

# The sides take turns, so that a busy moment of the machine hits both.
round=1
while [ "$round" -le "$rounds" ]; do
	measure "$work/base" "base-$round"
	measure "$head" "head-$round"
	round=$((round + 1))
done

cd "$head"
status=0
go run ./test/load/compare "$work/results" >"$work/table.md" || status=$?
tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}" <"$work/table.md"
exit "$status"
