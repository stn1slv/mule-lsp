.PHONY: setup test parity lint format build plugin upgrade-deps clean

VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

setup:
	go mod download

test:
	go test -race -coverpkg=./... -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | tail -1

# Compares the rules with mule_lint.py. SKILLS is a checkout of mule-agent-skills.
parity:
	@test -d "$(SKILLS)/shared/scripts" || { echo "usage: make parity SKILLS=/path/to/mule-agent-skills"; exit 2; }
	MULE_AGENT_SKILLS="$(abspath $(SKILLS))" go test -count=1 ./internal/parity

lint:
	golangci-lint run
	@test -z "$$(go tool gofumpt -extra -l .)" || { echo "run make format"; exit 1; }

format:
	go tool gofumpt -extra -w .

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/mule-lsp ./cmd/mule-lsp

# The plugin folder with a server for this machine, for claude --plugin-dir and copilot --plugin-dir.
plugin: build
	mkdir -p plugin/server
	cp bin/mule-lsp plugin/server/

upgrade-deps:
	go get -u ./...
	go mod tidy

clean:
	rm -f coverage.out bin/mule-lsp plugin/server/mule-lsp
