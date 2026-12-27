.PHONY: proto lint test

proto: ## Valida os contratos e gera o código Go
	buf lint
	buf format --diff --exit-code
	buf generate

lint:
	go vet ./...

test:
	go test -race ./...
