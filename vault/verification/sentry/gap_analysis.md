# sentry Gap Analysis

## Coverage Gaps (not at ceiling)

### Functions untestable without real network:

| Function | Lines | Blocked by | Workaround |
|----------|-------|-----------|------------|
| `connectLoop` | ~180 | Real WebSocket server | Integration test |
| `readLoop` | ~100 | Real WebSocket server | Integration test |
| `sendLoop` | ~75 | Real WebSocket server | Integration test |
| `startForwardProxy` | ~30 | Real TCP listener | Integration test |
| `handleProxyClient` | ~90 | Real TCP CONNECT | Integration test |
| `startStorageServer` | ~110 | Real HTTP listener | Integration test |
| `handleDownload` | ~65 | Real edge cache setup | Integration test |
| `serveRange` | ~50 | Real cache files | Integration test |
| `streamFull` | ~35 | Real origin server | Integration test |
| `resolve` | ~35 | Real origin + cache | Integration test |
| `originMeta` | ~35 | Real origin HTTP | Integration test |
| `startEdgeCacheFromCommand` | ~75 | HTTP listener | Integration test |
| `prune` | ~40 | Large cache dir | Integration test |
| `doShutdown` | ~15 | `os.Exit` | Excluded |
| `main()` | ~60 | Entry point | Excluded |

### Testable but uncovered:

| Function | Coverage | Priority |
|----------|----------|----------|
| `doRestartVPS` | 0% (skipped on non-Linux) | High |
| `doOpenDataChannel` | 14.1% | High |
| `buildCustomSetup` | 47.4% | Medium |
| `buildWorkloadStartCmd` | 83.3% | Low |
| `doRemoveWorkload` | 83.3% | Low |
| `newExecutor` | 80% | Low |
| `defaultEdgeCacheDir` | 60% | Low |

## Maximum Achievable Coverage Without Integration Tests
~65-70%

## To Reach 90%
Need integration test framework with real WS/TCP/HTTP servers.
