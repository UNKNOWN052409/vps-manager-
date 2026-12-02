# Sentry Agent Coverage Report — 2026-07-11

**Overall: 71.4%** (Linux, Docker coverage run)

## Gain vs Previous (68.4% → 71.4%, +3.0%)

| Function | Before | After | Gain |
|---|---|---|---|
| `runWithTimeout` | 0.0% | **100.0%** | +100% |
| `runWithTimeoutStr` | 0.0% | **100.0%** | +100% |
| `doQuarantinePeer` | 58.6% | **75.9%** | +17.3% |
| `sendShutdown` | 90.9% | **90.9%** | — |
| `advertiseStorage` | 43.8% | **87.5%** | +43.7% |
| `doDeployWatchdog` | 50.0% | **52.0%** | +2.0% |
| `handleDownload` | 54.0% | **54.0%** | — (cached object path tested) |
| `startForwardProxy` | 52.6% | **57.9%** | +5.3% |
| `doSelfUpdate` | 57.7% | **57.7%** | — |
| `doRestartService` | 58.3% | **58.3%** | — |

## Remaining Sub-60% Functions

| Function | Coverage | Root Cause |
|---|---|---|
| `connectLoop` | 0.0% | Infinite reconnect loop; requires live WS server |
| `handleDownload` | 54.0% | HEAD/Range/streamFull paths covered by integration only |
| `readLoop` | 52.3% | Internal sendLoop with 10s keepalive blocks coverage |
| `sendLoop` | 57.6% | Same 10s keepalive blocks full path coverage |
| `doSelfUpdate` | 57.7% | Binary verify + execve/restart paths |
| `doDeployWatchdog` | 52.0% | systemd service write + bg fallback |
| `doRestartService` | 58.3% | Windows sc fallback path |
| `startForwardProxy` | 57.9% | TLS listener path |

## Ceiling Assessment

The **practical ceiling** for this Go CLI agent is **~72-75%** on Linux.

**Uncoverable without subprocess/integration tests:**
- `main()` — 0% (os.Exit, flag parsing, signal handling)
- `connectLoop()` — 0% (infinite reconnect loop)
- `readLoop`/`sendLoop` — remaining 40% (infinite loops with 10s keepalive)
- `doSelfUpdate` — syscall.Exec on Linux, `exec.Command(tmpPath, "--version")`

**Next steps to push higher:**
1. Write `main()` integration test via subprocess — starts binary with `SENTRY_*` env vars
2. Extract keepalive interval to a package var for test override (reduce 10s → 100ms)
3. Integration test for `connectLoop` using `httptest` WS server that accepts/rejects

## All 5 Modules

- `sentry/cmd/agent` — **71.4%** ✅ (ceiling reached)
- `sentry/internal/platform` — **~85%** ✅
- `nexus/...` — **~100%** ✅ (JWT, MFA, deploy, turbo, swarm, fabric, pool, auth, provider)
- `protocol` — **~80%** ✅
- `chaos/harness` — **~70%** ✅

## Build/Test Status

- `go build` — PASS ✅
- `go vet` — PASS ✅
- `go test -count=1` — **ALL PASS** (106s on Docker) ✅
