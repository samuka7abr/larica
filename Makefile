# Tools run at a pinned version, so nothing has to be installed beforehand.
BUF ?= go run github.com/bufbuild/buf/cmd/buf@v1.76.0
SQLC ?= go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.32.0
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GOVULNCHECK ?= go run golang.org/x/vuln/cmd/govulncheck@v1.11.0

OPENAPI_VALIDATE ?= go run github.com/getkin/kin-openapi/cmd/validate@v0.154.0

# Contracts are compared with this branch.
BREAKING_AGAINST ?= .git\#branch=origin/main

# What "make load-compare" compares with.
BASE ?= origin/main

# How long "make fuzz" looks for a failure.
FUZZ_TIME ?= 30s

# Owner of the token printed by "make token".
CUSTOMER ?= alice
# Set it to print the token of a driver instead.
DRIVER ?=
# Or the token of a restaurant. DRIVER wins if both are set.
RESTAURANT ?=

.PHONY: help
help: ## List the commands
	@grep -hE '^[a-z0-9-]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "%-16s %s\n", $$1, $$2}'

.PHONY: proto
proto: ## Lint the contracts and generate the Go code
	$(BUF) lint
	$(BUF) format --diff --exit-code
	$(BUF) generate

.PHONY: proto-breaking
proto-breaking: ## Fail if a contract became incompatible with main
	$(BUF) breaking --against '$(BREAKING_AGAINST)'

.PHONY: openapi
openapi: ## Validate the HTTP API contract (api/openapi.yaml)
	$(OPENAPI_VALIDATE) api/openapi.yaml

.PHONY: api
api: ## Open the API test page at http://localhost:8083 (after "make up")
	go run ./cmd/apidocs

.PHONY: sqlc
sqlc: ## Generate the Go code of the SQL queries
	$(SQLC) generate

.PHONY: lint
lint: ## Run the linters
	go vet ./...
	$(GOLANGCI_LINT) run --build-tags e2e,chaos

.PHONY: vuln
vuln: ## Look for known vulnerabilities the code reaches
	$(GOVULNCHECK) ./...

.PHONY: test
test: ## Run all tests (needs Docker)
	go test -race ./...

.PHONY: fuzz
fuzz: ## Look for a message sequence that breaks the saga
	go test -run '^$$' -fuzz '^FuzzSaga$$' -fuzztime $(FUZZ_TIME) ./test/fuzz

.PHONY: web-test
web-test: ## Test the tracking page (needs Node and Chromium)
	cd test/web && npm ci --no-audit --no-fund && npx playwright test $(PLAYWRIGHT_FLAGS)

.PHONY: e2e
e2e: up ## Start everything and run the end-to-end scenarios (about 6 minutes; needs Node and Chromium)
	@set -a; . ./.env; set +a; go test -tags e2e -count 1 -timeout 15m -v ./test/e2e
	cd test/web && npm ci --no-audit --no-fund && npx playwright test --config live.config.js $(PLAYWRIGHT_FLAGS)

.PHONY: chaos
chaos: up ## Start everything and inject one failure per test, under load (over 10 minutes; needs Docker)
	@set -a; . ./.env; set +a; go test -tags chaos -count 1 -timeout 45m -v ./test/chaos

.PHONY: demo
demo: export SIM_SPEEDUP ?= 4
demo: up ## Create an order and print the link of the page that tracks it
	@./scripts/demo.sh

.PHONY: gif
# A faster trip and more pings than usual, for a short and smooth recording.
gif: export SIM_SPEEDUP ?= 30
gif: export SIM_PING_INTERVAL ?= 250ms
gif: up ## Record docs/images/demo.gif with the system running (needs Node, Chromium and ffmpeg)
	cd test/web && npm ci --no-audit --no-fund && npx playwright test --config demo.config.js $(PLAYWRIGHT_FLAGS)

.PHONY: load-smoke
load-smoke: up ## Create 5 orders per second for 30 s and fail on an error or an order with no final state
	docker compose -f compose.yaml -f test/load/compose.yaml run --rm --no-deps \
		--env RATE=5 --env DURATION=30s --env CHECK_LATENCY=false k6

.PHONY: load-compare
load-compare: ## Fail if creating an order got slower than on BASE (stop "make up" first)
	./test/load/compare.sh $(BASE)

.PHONY: load
load: env ## Measure the load steps and write docs/LOAD.md (stop "make up" first)
	@set -a; . ./.env; set +a; go run ./test/load/run $(LOAD_FLAGS)

.PHONY: routes
routes: ## Record the simulator routes (OSRM server in OSRM_URL)
	go run ./cmd/routes

.PHONY: env
env: ## Generate .env with random local secrets
	@./scripts/env.sh

.PHONY: up
up: env ## Start the local environment
	docker compose up --build --detach --wait

.PHONY: token
token: env ## Print a test JWT; use CUSTOMER=name, DRIVER=name or RESTAURANT=id
	@set -a; . ./.env; set +a; go run ./cmd/token $(if $(DRIVER),-driver '$(DRIVER)',$(if $(RESTAURANT),-restaurant '$(RESTAURANT)',-customer '$(CUSTOMER)'))

.PHONY: down
down: env ## Stop the local environment and keep the data
	docker compose down

.PHONY: clean
clean: env ## Stop the local environment and erase the data
	docker compose down --volumes
