.PHONY: build build-twins build-all clean test test-changed vet goreleaser-check release-local verify-registry validate-schemas

VERSION ?= dev
GORELEASER ?= goreleaser
LDFLAGS := -ldflags "-s -w -X main.version=$(VERSION)"

TWINS := stripe twilio resend posthog logodev xero qbo smile loyaltylion

build: ## Build the wt CLI binary
	go build $(LDFLAGS) -o bin/wt ./cmd/wt/
	@echo "Built bin/wt (version=$(VERSION))"

build-twins: ## Build all twin binaries
	@mkdir -p bin
	$(foreach twin,$(TWINS),go build -o bin/twin-$(twin) ./twin-$(twin)/cmd/twin-$(twin)/;)
	@echo "Built twins: $(TWINS)"

build-all: build build-twins ## Build wt CLI and all twins

clean: ## Remove build artifacts
	rm -rf bin/ dist/

test: ## Run all tests, twinkit included (it is its own module)
	go test ./... -count=1
	cd twinkit && go test ./... -count=1

test-changed: ## Run the tests a change against origin/main can affect
	go test $$(./scripts/select-tests origin/main) -count=1
	@tk=$$(./scripts/select-tests --module twinkit origin/main); [ -z "$$tk" ] || { cd twinkit && go test $$tk -count=1; }

vet: ## Run go vet
	go vet ./...

goreleaser-check: ## Validate Goreleaser config
	$(GORELEASER) check

release-local: ## Build cross-platform release artifacts into dist/ using Goreleaser
	$(GORELEASER) release --snapshot --clean

validate-schemas: ## Validate all twin JSON files against their schemas
	go run ./cmd/validate-schemas/

verify-registry: ## Validate the live twin registry
	go run ./cmd/verify-registry

build-content-api: ## Build the content API server
	go build $(LDFLAGS) -o bin/content-api ./cmd/content-api/
