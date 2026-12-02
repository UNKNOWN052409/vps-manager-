# Fabric by Fancide — Developer Guide

## Prerequisites

- **Go 1.25+** (workspace uses go 1.26.3)
- **gcc** or **clang** (for CGO — required by some dependencies)
- **git** (for version control)
- **make** (for build targets)

**Optional:**
- [delve](https://github.com/go-delve/delve) for debugging
- `golangci-lint` for advanced linting
- Wireshark/tcpdump for network debugging

## Quick Start

```bash
# Clone the repository
git clone <repo-url>
cd vps-manager

# Build everything
make build

# Run all tests
make test

# Run vet on all modules
make vet
```

## Module Build Commands

Each module can be built individually:

```bash
# Core server (the main control plane)
cd nexus && go build ./...

# CLI tool (fabric commands)
cd client && go build ./...

# Cell agent (runs on each compute node)
cd sentry && go build ./...

# Shared protocol types
cd protocol && go build ./...

# Chaos testing harness
cd chaos/harness && go build ./...

# Scale testing
cd scale_test && go build ./...

# Or use Makefile shortcuts
make nexus
make client
make sentry
make protocol
make chaos
make scale
```

## Test Commands

```bash
# All modules
make test

# Individual modules
make test-nexus
make test-client
make test-sentry
make test-protocol
make test-chaos
make test-scale

# Manual with options
cd nexus && go test ./... -count=1 -race -v

# Coverage for a specific package
cd nexus && go test ./internal/evolution/... -coverprofile=cover.out -count=1
go tool cover -html=cover.out -o cover.html

# Short mode (skips integration tests)
cd nexus && go test ./... -short -count=1

# Run a specific test
cd nexus && go test ./internal/planner/... -run TestPlanner_CapabilityScorerDelegation -v -count=1
```

## Running the Server Locally

```bash
cd nexus

# Required env vars
export NEXUS_AUTH_TOKEN="dev-token-change-in-production"
export NEXUS_DISABLE_TLS=true
export FABRIC_ALLOW_INSECURE_CORE=true
export BIND_HOST="127.0.0.1"

# Optional overrides
export NEXUS_PORT=9090
export NEXUS_ID="dev-core"
export NEXUS_DATA_DIR="/tmp/fabric-data"

# Start the server
go run ./cmd/server
```

The server will be available at `http://127.0.0.1:9090/health`

### Testing the Server

```bash
# Health check
curl -s http://127.0.0.1:9090/health

# Stats (requires auth token)
curl -s -H "Authorization: Bearer $NEXUS_AUTH_TOKEN" http://127.0.0.1:9090/api/stats
```

## Running the Sentry Agent

```bash
cd sentry

# Required env vars
export SENTRY_NODE_ID="test-node-1"
export SENTRY_CORE_URL="ws://127.0.0.1:9090/ws"
export SENTRY_AUTH_TOKEN="dev-token-change-in-production"
export SENTRY_ALLOW_INSECURE=true

# Start the agent
go run ./cmd/agent
```

## Adding a New Package

1. Create the directory under the appropriate module:
   ```bash
   mkdir -p nexus/internal/yourpackage
   ```

2. Create `yourpackage.go` with the package declaration:
   ```go
   package yourpackage

   // Package yourpackage does X.
   ```

3. Create `yourpackage_test.go` with tests.

4. Import from other packages as needed. All `nexus/internal/...` packages can
   import from each other. External packages import from `github.com/omega-vps/nexus/...`.

5. Build and test:
   ```bash
   cd nexus && go build ./internal/yourpackage/...
   cd nexus && go test ./internal/yourpackage/... -count=1
   ```

## Adding a New HTTP Endpoint

1. Create the handler in `nexus/cmd/server/handlers/` or as a closure in `main.go`:
   ```go
   mux.HandleFunc("/api/your-endpoint", func(w http.ResponseWriter, r *http.Request) {
       // Parse request
       // Validate auth
       // Process
       // Return JSON
   })
   ```

2. Add authentication middleware if needed (most endpoints require `Authorization: Bearer <token>`):
   ```go
   mux.Handle("/api/your-endpoint", authMiddleware(yourHandler))
   ```

3. Add the route registration in `nexus/cmd/server/main.go` in the `setupRoutes()` section.

4. Test:
   ```bash
   curl -s -H "Authorization: Bearer $NEXUS_AUTH_TOKEN" http://127.0.0.1:9090/api/your-endpoint
   ```

## Adding a New Command to the CLI

1. Create a new file in `client/cmd/omegavps/yourcommand.go`:
   ```go
   func cmdYourCommand(args []string) {
       // Parse flags
       // Make API call
       // Print result
   }
   ```

2. Register in `client/cmd/omegavps/main.go`:
   ```go
   case "yourcommand":
       cmdYourCommand(args[1:])
   ```

## Debugging

### Using Delve

```bash
# Start server with debugger
cd nexus && dlv debug ./cmd/server -- \
    -auth-token "debug-token" \
    -port 9090

# Set breakpoint and run
(dlv) break nexus/cmd/server/main.go:150
(dlv) continue
```

### Logging

The server uses Go's standard `log` package for now. Enable debug logging:
```bash
export NEXUS_DEBUG=true
```

Sentry agent logs to stdout. Redirect to file:
```bash
go run ./cmd/agent > sentry.log 2>&1
```

### Common Issues

| Problem | Likely Cause | Fix |
|---------|-------------|-----|
| `go build` fails with missing dependency | `go.sum` out of date | `cd module && go mod tidy` |
| Server won't start (port in use) | Another instance running | Change `NEXUS_PORT` or kill existing process |
| Sentry can't connect to Core | Wrong URL or auth token | Verify `SENTRY_CORE_URL` and `SENTRY_AUTH_TOKEN` |
| Tests fail with `sqlite_busy` | Parallel test conflict | Re-run with `-count=1 -p=1` |
| CGO errors | Missing gcc/clang | Install build tools (`apt install build-essential` on Ubuntu) |
| `go test` timeout | Integration test running | Use `-short` flag or set higher timeout: `-timeout 300s` |

## Adding a New Runtime Adapter

1. Create the adapter file in `nexus/internal/adapter/`:
   ```go
   package adapter

   type YourRuntimeAdapter struct {
       // fields
   }

   func NewYourRuntimeAdapter() *YourRuntimeAdapter {
       return &YourRuntimeAdapter{}
   }

   func (a *YourRuntimeAdapter) Type() protocol.WorkloadType {
       return protocol.WorkloadYourType
   }
   ```

2. Register in `nexus/internal/adapter/adapter.go` by adding to `MustRegisterAll()`.

3. Add the workload type constant to `protocol/message.go`.

4. Add deployment logic in `sentry/cmd/agent/main.go` in the `doDeployWorkload` switch.

5. Test with `make build && make test`.

## CI/CD

The project does not currently have CI configured. To set up GitHub Actions:

1. Create `.github/workflows/ci.yml`
2. Use the Makefile targets: `make build`, `make test`, `make vet`
3. Add steps for Go 1.25+ setup, caching, and parallel module testing

See `ROADMAP_AUDIT.md` Part 13 for production deployment plans.

## Code Style

- Run `gofmt` on all files before committing (Go standard formatting)
- Run `go vet ./...` — no warnings allowed
- Tests must use `-count=1` to avoid caching false passes
- Tests must not use `assert(true)` or placeholder verifications
- Integration/system tests use `//go:build system` tag
- Concurrency tests must use `-race` flag
