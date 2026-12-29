# Tools run at a pinned version, so nothing has to be installed beforehand.
BUF ?= go run github.com/bufbuild/buf/cmd/buf@v1.76.0
SQLC ?= go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.32.0
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
HELM ?= go run helm.sh/helm/v4/cmd/helm@v4.3.3
KIND ?= go run sigs.k8s.io/kind@v0.33.0
KUBECONFORM ?= go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0

# Contracts are compared with this branch.
BREAKING_AGAINST ?= .git\#branch=origin/main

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

.PHONY: sqlc
sqlc: ## Gera o código Go das consultas SQL
	$(SQLC) generate

.PHONY: lint
lint: ## Roda os linters
	go vet ./...
	$(GOLANGCI_LINT) run --build-tags e2e,charts,kind,gitops,chaos,kindchaos,mesh

.PHONY: test
test: ## Roda todos os testes (precisa do Docker)
	go test -race ./...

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

.PHONY: load-smoke
load-smoke: up ## Cria 5 pedidos por segundo por 30 s e falha por erro ou pedido sem estado final
	docker compose -f compose.yaml -f test/load/compose.yaml run --rm --no-deps \
		--env RATE=5 --env DURATION=30s --env CHECK_LATENCY=false k6

.PHONY: load
load: env ## Mede os degraus de carga e grava docs/CARGA.md (pare o "make up" antes)
	@set -a; . ./.env; set +a; go run ./test/load/run $(LOAD_FLAGS)

# The schemas of Kubernetes and of the PodMonitor are fetched from GitHub.
KUBERNETES_VERSION ?= 1.37.0
CRD_SCHEMAS = https://raw.githubusercontent.com/datreeio/CRDs-catalog/b2fda0af6c83ddb67f0f3190d0170c5daac622e6/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json

.PHONY: routes
routes: ## Grava as rotas do simulador (servidor OSRM em OSRM_URL)
	go run ./cmd/routes

.PHONY: charts
charts: ## Valida os charts (sem Docker e sem cluster)
	@set -e; for chart in order payment restaurant delivery notification realtime simulator; do \
		$(HELM) dependency build charts/$$chart; \
		$(HELM) lint --strict charts/$$chart --values test/charts/values.yaml; \
		$(HELM) template $$chart charts/$$chart --values test/charts/values.yaml --set common.podMonitor.enabled=true --set common.replicas=2 | \
			$(KUBECONFORM) -strict -summary -kubernetes-version $(KUBERNETES_VERSION) \
				-schema-location default -schema-location '$(CRD_SCHEMAS)'; \
	done
	@set -e; for chart in kafka postgres; do \
		$(HELM) lint --strict deploy/$$chart; \
		$(HELM) template deploy/$$chart | $(KUBECONFORM) -strict -summary -kubernetes-version $(KUBERNETES_VERSION) \
			-schema-location default -schema-location '$(CRD_SCHEMAS)'; \
	done
	@set -e; for chart in dashboards secrets gateway; do \
		$(HELM) lint --strict deploy/$$chart; \
		$(HELM) template deploy/$$chart | $(KUBECONFORM) -strict -summary -kubernetes-version $(KUBERNETES_VERSION) \
			-schema-location default -schema-location '$(CRD_SCHEMAS)'; \
	done
	@set -e; for environment in kind eks; do \
		values=deploy/environments/$$environment/gitops.yaml; \
		$(HELM) lint --strict deploy/argocd --values $$values; \
		$(HELM) template deploy/argocd --values $$values | $(KUBECONFORM) -strict -summary -kubernetes-version $(KUBERNETES_VERSION) \
			-schema-location default -schema-location '$(CRD_SCHEMAS)'; \
	done
	$(KUBECONFORM) -strict -summary -kubernetes-version $(KUBERNETES_VERSION) deploy/cluster-tests
	HELM='$(HELM)' go test -tags charts -count 1 ./test/charts

RUN_KIND = @set -a; . ./.env; KIND='$(KIND)'; HELM='$(HELM)'; set +a; ./scripts/kind.sh
# The same script, for the cluster of the failure tests.
RUN_KIND_CHAOS = @set -a; . ./.env; KIND='$(KIND)'; HELM='$(HELM)'; \
	KIND_NAME=larica-chaos; KIND_OVERLAY=deploy/environments/kind-chaos; set +a; ./scripts/kind.sh
# Where the test finds that cluster.
KIND_CHAOS_TEST = CHAOS_API=http://localhost:8180 CHAOS_BROKER=localhost:9194 CHAOS_POSTGRES=localhost:5532

.PHONY: kind
kind: env ## Sobe tudo em um cluster kind descartável
	$(RUN_KIND) up

.PHONY: kind-e2e
kind-e2e: kind ## Sobe tudo no kind e roda os testes do cluster
	$(RUN_KIND) e2e

.PHONY: gitops-e2e
gitops-e2e: env ## Sobe um kind só com o Git, pelo Argo CD, e testa (REVISION=<branch ou SHA enviado>)
	$(RUN_KIND) gitops
	$(RUN_KIND) gitops-e2e

.PHONY: kind-logs
kind-logs: env ## Imprime o estado, os eventos e os logs do cluster kind
	$(RUN_KIND) logs

.PHONY: kind-down
kind-down: env ## Apaga o cluster kind
	$(RUN_KIND) down

.PHONY: kind-chaos
kind-chaos: env ## Sobe um kind com 3 nós e injeta falhas, sob carga (cerca de 15 minutos; precisa do Docker)
	$(RUN_KIND_CHAOS) up
	@set -a; . ./.env; set +a; $(KIND_CHAOS_TEST) go test -tags kindchaos -count 1 -timeout 45m -v ./test/chaos

.PHONY: kind-chaos-logs
kind-chaos-logs: env ## Imprime o estado, os eventos e os logs do kind do caos
	$(RUN_KIND_CHAOS) logs

.PHONY: kind-chaos-down
kind-chaos-down: env ## Apaga o kind do caos
	$(RUN_KIND_CHAOS) down

# A kind with everything from Git, by Argo CD, where the scenarios of "make e2e"
# run.
RUN_SCENARIOS = @set -a; . ./.env; KIND='$(KIND)'; HELM='$(HELM)'; \
	KIND_NAME=larica-scenarios; KIND_OVERLAY=deploy/environments/kind-scenarios; set +a; ./scripts/kind.sh

.PHONY: kind-scenarios
kind-scenarios: env ## Roda os cenários do make e2e contra um kind com Argo CD (cerca de 30 minutos; pare o "make up" antes; REVISION=<branch ou SHA enviado>)
	$(RUN_SCENARIOS) gitops
	$(RUN_SCENARIOS) open
	@set -a; . ./.env; set +a; E2E_CLUSTER=larica-scenarios go test -tags e2e -count 1 -timeout 25m -v ./test/e2e
	cd test/web && npm ci --no-audit --no-fund && E2E_CLUSTER=larica-scenarios npx playwright test --config live.config.js $(PLAYWRIGHT_FLAGS)

.PHONY: kind-scenarios-logs
kind-scenarios-logs: env ## Imprime o estado, os eventos e os logs do kind dos cenários
	$(RUN_SCENARIOS) logs

.PHONY: kind-scenarios-down
kind-scenarios-down: env ## Apaga o kind dos cenários
	$(RUN_SCENARIOS) down

.PHONY: mesh
mesh: kind ## Mede o kind sem e com o Istio ambient e testa o modo estrito (cerca de 25 minutos)
	@set -a; . ./.env; HELM='$(HELM)'; set +a; ./scripts/mesh.sh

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
