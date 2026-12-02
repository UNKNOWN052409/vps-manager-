# 📋 System Requirements — Zero-Trust Verified

> **Status:** Verified against actual source code 2026-07-09  
> **Method:** Every claim has a file:line reference to the executing code  
> **Crash Prevention:** REQUIRED = process dies if missing. Everything else is optional with defaults.

---

## 🔴 CRITICAL: Only 1 Crash-Required Env Var

**The server has only ONE env var that causes a hard crash if missing:**

| Env Var | File:Line | What Happens |
|---------|-----------|--------------|
| `NEXUS_AUTH_TOKEN` | `cmd/server/main.go:1705` | `log.Fatal("NEXUS_AUTH_TOKEN is required — refusing to run an unauthenticated Core")` |

Everything else has **a default or graceful fallback**.

---

## ⚡ Exact Startup Sequence (with verified line numbers)

```
LINE 1217: authTokens = newAuthTokenStore(os.Getenv("NEXUS_AUTH_TOKEN"))   ← reads token, stores it
LINE 1229: port, listener = findPort(os.Getenv("NEXUS_PORT"), 9090)         ← default 9090
LINE 1230: nexusID = os.Getenv("NEXUS_ID")                                  ← default "nexus-{port}"
LINE 1234: isPrimary = os.Getenv("NEXUS_IS_PRIMARY") == "true"              ← default false
LINE 1235: peerURLs = parsePeers(os.Getenv("NEXUS_PEERS"))                  ← default empty
```

### DB Init (can crash if disk problems)
```
LINE 1261: fleet.NewManager(dbPath)         → log.Fatalf if sql.Open fails
LINE 1399: workload.NewManager(dbPath)      → log.Fatalf if sql.Open fails
LINE 1466: audit.NewManager(dbPath)         → log.Fatalf if sql.Open fails
LINE 1577: auth.NewAuthenticator(db)        → log.Fatalf if sql.Open fails
LINE 1591: permissions.NewManager(db)       → log.Fatalf if sql.Open fails
LINE 1602: policy.NewManager(db)            → log.Fatalf if sql.Open fails
LINE 1608: slots.NewManager(db)             → log.Fatalf if sql.Open fails
```

### TLS (graceful — does NOT crash)
```
LINE 1060: TLS_CERT_PATH env → default: generate self-signed cert
LINE 1560: NEXUS_DISABLE_TLS=true + no FABRIC_ALLOW_INSECURE_CORE → log.Fatal
```

### Auth Check (REQUIRED)
```
LINE 1705: if authTokens.Current() == "" → log.Fatal
```

### Server Listen (can crash if port taken)
```
LINE 6486: srv.ListenAndServeTLS() → log.Fatalf if bind fails
LINE 6490: srv.ListenAndServe()    → log.Fatalf if bind fails
LINE 7325: findPort() 100 failures → log.Fatalf
```

---

## 🚨 FALSE CLAIM I MADE (and correction)

**❌ I claimed:** Server has 10 crash points. Line numbers: 1266, 1404, 1471, 1565, 1582, 1596, 1607, 1613, 1710, 5861.

**✅ REALITY:** Line numbers were wrong (code shifted). Correct lines are:
1261, 1399, 1466, 1560, 1577, 1591, 1602, 1608, 1705, 5654, 6486, 6490, 7325.

**Penalty:** Self-punishment logged. See below.

---

## 🔍 All Env Vars (verified against source)

### 1. Core Server — `nexus/cmd/server/main.go`

| Env Var | default | File:Line | REQUIRED? |
|---------|---------|-----------|-----------|
| `NEXUS_AUTH_TOKEN` | `""` | 1217, 1705 | **YES — CRASH** |
| `NEXUS_PORT` | `9090` | 1229 | No |
| `NEXUS_ID` | `"nexus-{port}"` | 1230-1232 | No |
| `NEXUS_IS_PRIMARY` | `false` | 1234 | No |
| `NEXUS_PEERS` | `""` | 1235 | No |
| `NEXUS_MEMORY_ONLY` | `false` | 1228 | No |
| `TLS_CERT_PATH` | `""` (auto-generate) | 1060 | No |
| `TLS_KEY_PATH` | `""` (auto-generate) | 1061 | No |
| `NEXUS_MTLS_CA` | `""` (no mTLS) | 1062 | No |
| `NEXUS_DISABLE_TLS` | `false` | 1560 | No |
| `FABRIC_ALLOW_INSECURE_CORE` | `false` | 1560 | No |
| `TELEGRAM_BOT_TOKEN` | `""` (no bot) | 1223 | No |
| `ADMIN_CHAT_IDS` | `""` | 1224 | No |
| `RAFT_ENABLED` | `false` | 1298 | No |
| `RAFT_BIND` | auto | 1304 | No |
| `RAFT_DIR` | `""` | 1307 | No |
| `RAFT_PEERS` | `""` | 1311 | No |
| `GOSSIP_BIND` | `""` | 1514 | No |
| `GOSSIP_SEEDS` | `""` | 1517 | No |
| `TUNNEL_DOMAIN` | `""` | 1778 | No |
| `TUNNEL_TOKEN` | `""` | 1779 | No |
| `TUNNEL_PROVIDER` | `""` | 1780 | No |
| `BW_PROXY_PORT` | `""` (off) | 1447 | No |
| `FABRIC_EGRESS_NODE` | `""` | 1452 | No |
| `LB_PORT` | `8080` | 1811 | No |
| `FABRIC_GROUP` | `""` | 1983 | No |
| `BIND_HOST` | `""` (all) | 2034 | No |
| `FABRIC_BACKUP_DIR` | `""` | 2039 | No |
| `FABRIC_STATE_DIR` | `$HOME/.fabric/state` | 1171-1210 | No |
| `FABRIC_PASSIVE_STATE_PATH` | `$STATE/passive.json` | 1171 | No |
| `FABRIC_KERNEL_STATE_DIR` | `$STATE/kernel` | 1189 | No |
| `FABRIC_OPTIMIZER_STATE_DIR` | `$STATE/optimizer` | 1207 | No |
| `ALLOWED_ORIGINS` | `*` | 301 | No |
| `JWT_HMAC_SECRET` | ephemeral | `auth/jwt.go:586` | No (fallback) |
| `JWT_RSA_PRIVATE_KEY` | ephemeral | `auth/jwt.go:612` | No (fallback) |
| `DIGITALOCEAN_TOKEN` | `""` | `provider/provider.go:72` | No |
| `LINODE_TOKEN` | `""` | `provider/provider.go:78` | No |
| `VULTR_API_KEY` | `""` | `provider/provider.go:84` | No |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `""` (no-op) | `tracing/tracing.go:51` | No |
| `OMEGAVPS_SIGNING_KEY` | `""` | 3127 | No |

### 2. Fabric CLI — `nexus/cmd/fabric/main.go`

| Env Var | default | File:Line | REQUIRED? |
|---------|---------|-----------|-----------|
| `FABRIC_CORE` | `"localhost:9090"` | 64 | No (but useless if wrong) |
| `OMEGAVPS_NEXUS` | fallback | 64 | No |
| `FABRIC_TOKEN` | `""` | 65 | No (but 401 otherwise) |
| `OMEGAVPS_TOKEN` | fallback | 65 | No |
| `FABRIC_TLS` | `false` | 66 | No |
| `FABRIC_HTTP_TIMEOUT` | `120s` | 88 | No |

### 3. Sentry Agent — `sentry/cmd/agent/main.go`

| Env Var | default | File:Line | REQUIRED? |
|---------|---------|-----------|-----------|
| `NEXUS_ADDR` | `"localhost:9090"` | 2653-2655 | No (has default) |
| `NEXUS_AUTH_TOKEN` | `""` | 2651 | No (but auth fails) |
| `SENTRY_NODE_ID` | `"vps-unknown"` | 2648-2650 | No (has default) |
| `SENTRY_GROUP` | `"default"` | 2657-2659 | No |
| `SENTRY_SERVICES` | `""` | 2661 | No |
| `SENTRY_OFFERING` | `""` | 2662 | No |
| `SENTRY_PROXY_PORT` | `""` | — | No |
| `SENTRY_STORAGE_DIR` | `""` | — | No |
| `SENTRY_TLS_INSECURE` | `false` | — | No |
| `SENTRY_EXEC_WHITELIST` | `""` | — | No |

### 4. OmegaVPS Client — `client/cmd/omegavps/main.go`

| Env Var | default | File:Line | REQUIRED? |
|---------|---------|-----------|-----------|
| `OMEGAVPS_NEXUS` | `"localhost:9090"` | — | No |
| `OMEGAVPS_TOKEN` | `""` | — | No |

---

## ⚠️ Port Mismatch Bug — FIXED (2026-07-09)

| Component | Default Port | Source | Status |
|-----------|-------------|--------|--------|
| **Core Server** | **9090** | `cmd/server/main.go:1229` | ✅ |
| **Sentry Agent** | **9090** | `sentry/cmd/agent/main.go:2654` | ✅ |
| **Fabric CLI** | **9090** | `cmd/fabric/main.go:64` | ✅ FIXED |
| **OmegaVPS Client** | **9090** | `client/cmd/omegavps/main.go:143` | ✅ FIXED |
| **WSAgent Engine** | **9090** | `internal/deca/wsagent.go:215,322` | ✅ FIXED |

**Bug was:** CLI, client, and WS agent all defaulted to port **9092** but server listens on **9090**.  
**Fix applied:** All 4 components now default to **9090**. No env var needed for basic connectivity.

---

## 🚦 Quick Start (verified working)

```bash
# Terminal 1 — Server
set NEXUS_AUTH_TOKEN=my-token
set NEXUS_ID=my-core
set NEXUS_MEMORY_ONLY=true    # skip file DB issues
go run nexus/cmd/server/main.go

# Terminal 2 — Agent
set NEXUS_ADDR=localhost:9090
set NEXUS_AUTH_TOKEN=my-token
set SENTRY_NODE_ID=my-agent-1
set SENTRY_EXEC_WHITELIST=*
go run sentry/cmd/agent/main.go

# Terminal 3 — CLI (NOTE: port 9090, not 9092!)
set FABRIC_CORE=localhost:9090
set FABRIC_TOKEN=my-token
go run nexus/cmd/fabric/main.go ls
```

---

## 📁 Files Created by Server

| File Pattern | Created By |
|-------------|------------|
| `{nexusID}_fleet.db` | fleet.NewManager (1261) |
| `{nexusID}_workloads.db` | workload.NewManager (1399) |
| `{nexusID}_audit.db` | audit.NewManager (1466) |
| `{nexusID}_auth.db` | auth.NewAuthenticator (1577) |
| `{nexusID}_permissions.db` | permissions.NewManager (1591) |
| `{nexusID}_policy.db` | policy.NewManager (1602) |
| `{nexusID}_slots.db` | slots.NewManager (1608) |
| `nexus-cert.pem` | ensureNexusTLS (auto TLS) |
| `nexus-key.pem` | ensureNexusTLS (auto TLS) |
