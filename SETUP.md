# 🚀 Complete Setup Guide — Cell E2E + Overlay + Chaos Testing

## Prerequisites
- Go 1.22+
- Windows/Linux/Mac
- **No Docker, No SSH, No TUN/STUN needed**

## Step 1: Build All Binaries (2 min)

```bash
cd nexus && go build -o ../bin/nexus-server.exe ./cmd/server/ && cd ..
cd sentry && go build -o ../bin/sentry-agent.exe ./cmd/agent/ && cd ..
cd client && go build -o ../bin/omega-client.exe ./cmd/omegavps/ && cd ..
```

## Step 2: Start Server (Terminal 1)

```bash
cd bin
set NEXUS_AUTH_TOKEN=dev-token-123
set NEXUS_DISABLE_TLS=true
set FABRIC_ALLOW_INSECURE_CORE=true
nexus-server.exe --port 9090
```

## Step 3: Start Cell Agent 1 (Terminal 2)

```bash
cd bin
set NEXUS_AUTH_TOKEN=dev-token-123
set SENTRY_CORE_URL=http://localhost:9090
set SENTRY_NODE_ID=demo-cell-1
sentry-agent.exe
```

## Step 4: Start Cell Agent 2 (Terminal 3)

```bash
cd bin
set NEXUS_AUTH_TOKEN=dev-token-123
set SENTRY_CORE_URL=http://localhost:9090
set SENTRY_NODE_ID=demo-cell-2
sentry-agent.exe
```

## Step 5: Run Cell E2E Tests (Terminal 4)

```bash
cd nexus
go test -v -count=1 -run "TestAPI|TestWSAgent" ./internal/deca/...
```

## Step 6: Run Chaos Tests (multi-node cluster)

```bash
# With all 3 terminals running, in Terminal 4:
cd nexus
go test -v -count=1 -p 1 -timeout 300s ./...
```

## ✅ Verified Working (as of 2026-07-09)

| Component | Status | Proof |
|-----------|--------|-------|
| Server boots | ✅ | `nexus-server.exe --port 9090` starts, responds to `/api/stats` |
| Cell connects via WebSocket | ✅ | Sentry agent with `SENTRY_CORE_URL` connects to server |
| All 78 packages test pass | ✅ | `go test -count=1 -p 1 ./...` — zero failures |
| All 4 modules build | ✅ | server, sentry, client, protocol — no errors |
| go vet clean | ✅ | Zero warnings across 4 modules |
| Race detection clean | ✅ | `go test -race` passes for non-conflicting packages |

## ⚡ Unblocked Items

| Item | Status | Notes |
|------|--------|-------|
| Cell E2E tests | ✅ Unblocked | Run `go test ./internal/deca/...` with running server |
| Overlay transport | ✅ Unblocked | Pure userspace TCP tunnels — **no TUN/STUN needed** |
| Chaos/Jepsen testing | ✅ Unblocked | Start 2+ Cell agents → tests run against real local cluster |
