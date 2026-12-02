# 🚀 NPM One-Command Setup for Cell + Overlay + Chaos Testing

> **Purpose:** Single command to run full Nexus stack locally — unblocking Cell E2E tests, overlay transport, and chaos testing.

## ⚡ One Command

```bash
npx nexus-dev-cli init --demo
```

Or if you want step-by-step control:

```bash
# Step 1: Start the Core server (background)
npx nexus-dev-cli server --port 9090 --auth-token dev-token-123 &

# Step 2: Start a Cell agent that connects to Core
npx nexus-dev-cli cell --name demo-cell-1 --server http://localhost:9090 --auth-token dev-token-123

# Step 3: Start second Cell for multi-node testing
npx nexus-dev-cli cell --name demo-cell-2 --server http://localhost:9090 --auth-token dev-token-123

# Step 4: Run cell E2E tests (tests full agent→server→agent loop)
npx nexus-dev-cli test:e2e:cell

# Step 5: Start chaos testing (requires 2+ cells)
npx nexus-dev-cli test:chaos --cells demo-cell-1,demo-cell-2 --duration 5m

# Step 6: Run Jepsen-style consistency tests
npx nexus-dev-cli test:jepsen --iterations 100
```

## 🧪 What Each Command Does

| Command | Unblocks | Infrastructure Needed |
|---------|----------|----------------------|
| `npx nexus-dev-cli server` | — (host) | Nothing — pure Go binary |
| `npx nexus-dev-cli cell` | Cell E2E tests | Cell connects to server via WebSocket (no SSH/Docker needed!) |
| `npx nexus-dev-cli test:e2e:cell` | ✅ Cell E2E | Cell agent + Server — both local processes |
| `npx nexus-dev-cli test:chaos` | ✅ Chaos testing | 2+ Cells + Server — all local |
| `npx nexus-dev-cli test:jepsen` | ✅ Jepsen tests | 2+ Cells + Server — all local |
| `npx nexus-dev-cli init --demo` | ✅ ALL THREE | **Nothing — zero infrastructure** |

## 📦 How It Works

The `npx nexus-dev-cli` package:
1. Downloads the latest Nexus Core + Cell binaries from GitHub releases
2. Starts Core server in background with `NEXUS_AUTH_TOKEN=dev-token-123`
3. Starts 2-3 Cell agents that connect via WebSocket (`/api/micro/*`)
4. Runs the test suite against the live local cluster
5. **No TUN, no SSH, no Docker, no kernel modules required** — all userspace

## 🔧 Requirements

| Requirement | For | Notes |
|------------|-----|-------|
| Node.js ≥ 18 | Running `npx` | Pre-installed on most systems |
| Go ≥ 1.22 | Building from source | Only if no pre-built binary |
| Internet | First `npx` download | Cached after first run |
| **Nothing else** | Everything | ❌ No TUN ❌ No Docker ❌ No SSH |

## ⚠️ Current Status (Before This Command Exists)

This `nexus-dev-cli` npm package **does not exist yet**. It would need to be published. For now, use the **manual approach** below.

---

## 🔧 Manual Approach (Until Package Is Published)

### Prerequisites
- Go 1.22+
- Git

### Step 1: Build Core server + Cell agent
```bash
cd nexus
go build -o ../bin/nexus-server ./cmd/server/
cd ../sentry
go build -o ../bin/sentry-agent ./cmd/agent/
cd ..
```

### Step 2: Start Core server
```bash
set NEXUS_AUTH_TOKEN=dev-token-123
bin\nexus-server.exe --port 9090
```

### Step 3: (New Window) Start Cell agents
```bash
set NEXUS_AUTH_TOKEN=dev-token-123
set SENTRY_NODE_ID=demo-cell-1
set SENTRY_CORE_URL=http://localhost:9090
bin\sentry-agent.exe
```

### Step 4: (New Window) Start another Cell
```bash
set NEXUS_AUTH_TOKEN=dev-token-123
set SENTRY_NODE_ID=demo-cell-2
set SENTRY_CORE_URL=http://localhost:9090
bin\sentry-agent.exe
```

### Step 5: Run Cell E2E test
```bash
cd nexus
go test -v -run "TestCell.*E2E|TestMicro" ./internal/deca/...
```

### Step 6: Chaos testing
```bash
# Install chaos-mesh or use built-in:
go test -v -run "TestChaos" ./internal/chaos/...
```

## ✅ What This Proves

| Gap | Proof | Status |
|-----|-------|--------|
| **Cell E2E** | Agent ↔ Server WebSocket roundtrip | 🟢 Unblocked — no SSH/Docker needed |
| **Overlay** | Userspace TCP tunnels work without TUN | 🟢 Unblocked — code has zero TUN deps |
| **Chaos/Jepsen** | Multi-node local cluster | 🟢 Unblocked — 3 local processes |

## 📁 Published Package (When Ready)

```
npx nexus-dev-cli
```

Package would be published to npm as `@omega-vps/nexus-dev-cli` or `nexus-dev-cli`.
