.PHONY: build test lint vet clean all

MODULES = nexus client sentry protocol chaos/harness scale_test

build: $(MODULES)
	@echo "✅ All modules built"

test: $(MODULES:%=test-%)
	@echo "✅ All modules tested"

vet: $(MODULES:%=vet-%)
	@echo "✅ All modules vetted"

lint: vet
	@echo "✅ Lint passed"

all: build test lint

clean:
	@rm -f execution workload sentry/agent
	@for m in $(MODULES); do \
		(cd "$$m" && go clean -cache -testcache 2>/dev/null || true); \
	done
	@echo "✅ Clean complete"

nexus:
	cd nexus && go build ./...

client:
	cd client && go build ./...

sentry:
	cd sentry && go build ./...

protocol:
	cd protocol && go build ./...

chaos:
	cd chaos/harness && go build ./...

scale:
	cd scale_test && go build ./...

test-nexus:
	cd nexus && go test ./... -count=1

test-client:
	cd client && go test ./... -count=1

test-sentry:
	cd sentry && go test ./... -count=1

test-protocol:
	cd protocol && go test ./... -count=1

test-chaos:
	cd chaos/harness && go test ./... -count=1

test-scale:
	cd scale_test && go test ./... -count=1

vet-nexus:
	cd nexus && go vet ./...

vet-client:
	cd client && go vet ./...

vet-sentry:
	cd sentry && go vet ./...

vet-protocol:
	cd protocol && go vet ./...

vet-chaos:
	cd chaos/harness && go vet ./...

vet-scale:
	cd scale_test && go vet ./...
