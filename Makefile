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
help: ## Lista os comandos
	@grep -hE '^[a-z0-9-]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "%-16s %s\n", $$1, $$2}'

.PHONY: proto
proto: ## Valida os contratos e gera o código Go
	$(BUF) lint
	$(BUF) format --diff --exit-code
	$(BUF) generate

.PHONY: proto-breaking
proto-breaking: ## Falha se um contrato ficou incompatível com a main
	$(BUF) breaking --against '$(BREAKING_AGAINST)'

.PHONY: openapi
openapi: ## Valida o contrato das APIs HTTP (api/openapi.yaml)
	$(OPENAPI_VALIDATE) api/openapi.yaml

.PHONY: api
api: ## Abre em http://localhost:8083 a página para testar as APIs (depois do "make up")
	go run ./cmd/apidocs

.PHONY: sqlc
sqlc: ## Gera o código Go das consultas SQL
	$(SQLC) generate

.PHONY: lint
lint: ## Roda os linters
	go vet ./...
	$(GOLANGCI_LINT) run --build-tags e2e,chaos

.PHONY: vuln
vuln: ## Procura vulnerabilidades conhecidas que o código alcança
	$(GOVULNCHECK) ./...

.PHONY: test
test: ## Roda todos os testes (precisa do Docker)
	go test -race ./...

.PHONY: fuzz
fuzz: ## Procura uma sequência de mensagens que quebre a saga
	go test -run '^$$' -fuzz '^FuzzSaga$$' -fuzztime $(FUZZ_TIME) ./test/fuzz

.PHONY: web-test
web-test: ## Testa a página de acompanhamento (precisa do Node e de um Chromium)
	cd test/web && npm ci --no-audit --no-fund && npx playwright test $(PLAYWRIGHT_FLAGS)

.PHONY: e2e
e2e: up ## Sobe tudo e roda os cenários de ponta a ponta (cerca de 6 minutos; precisa do Node e de um Chromium)
	@set -a; . ./.env; set +a; go test -tags e2e -count 1 -timeout 15m -v ./test/e2e
	cd test/web && npm ci --no-audit --no-fund && npx playwright test --config live.config.js $(PLAYWRIGHT_FLAGS)

.PHONY: chaos
chaos: up ## Sobe tudo e injeta uma falha por teste, sob carga (mais de 10 minutos; precisa do Docker)
	@set -a; . ./.env; set +a; go test -tags chaos -count 1 -timeout 45m -v ./test/chaos

.PHONY: demo
demo: export SIM_SPEEDUP ?= 4
demo: up ## Cria um pedido e imprime o link da página que o acompanha
	@./scripts/demo.sh

.PHONY: gif
# A faster trip and more pings than usual, for a short and smooth recording.
gif: export SIM_SPEEDUP ?= 30
gif: export SIM_PING_INTERVAL ?= 250ms
gif: up ## Grava docs/images/demo.gif com o sistema rodando (precisa do Node, de um Chromium e do ffmpeg)
	cd test/web && npm ci --no-audit --no-fund && npx playwright test --config demo.config.js $(PLAYWRIGHT_FLAGS)

.PHONY: load-smoke
load-smoke: up ## Cria 5 pedidos por segundo por 30 s e falha por erro ou pedido sem estado final
	docker compose -f compose.yaml -f test/load/compose.yaml run --rm --no-deps \
		--env RATE=5 --env DURATION=30s --env CHECK_LATENCY=false k6

.PHONY: load-compare
load-compare: ## Falha se criar um pedido ficou mais lento que no BASE (pare o "make up" antes)
	./test/load/compare.sh $(BASE)

.PHONY: load
load: env ## Mede os degraus de carga e grava docs/CARGA.md (pare o "make up" antes)
	@set -a; . ./.env; set +a; go run ./test/load/run $(LOAD_FLAGS)

.PHONY: routes
routes: ## Grava as rotas do simulador (servidor OSRM em OSRM_URL)
	go run ./cmd/routes

.PHONY: env
env: ## Gera o .env com segredos locais aleatórios
	@./scripts/env.sh

.PHONY: up
up: env ## Sobe o ambiente local
	docker compose up --build --detach --wait

.PHONY: token
token: env ## Imprime um JWT de teste; use CUSTOMER=nome, DRIVER=nome ou RESTAURANT=id
	@set -a; . ./.env; set +a; go run ./cmd/token $(if $(DRIVER),-driver '$(DRIVER)',$(if $(RESTAURANT),-restaurant '$(RESTAURANT)',-customer '$(CUSTOMER)'))

.PHONY: down
down: env ## Derruba o ambiente local e mantém os dados
	docker compose down

.PHONY: clean
clean: env ## Derruba o ambiente local e apaga os dados
	docker compose down --volumes
