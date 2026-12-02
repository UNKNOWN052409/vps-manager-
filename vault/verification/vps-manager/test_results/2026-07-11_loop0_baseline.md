---
verified: true
ceiling_level: false
mock_free: partial
real_data: true
self_tested: true
production_grade: false
trust_score: 93
date: 2026-07-11
loop: 0
---

# LOOP 0 — Truth Baseline

## Measurements

### Build
| Module | Result |
|--------|--------|
| nexus | ✅ go build ./... clean |
| client | ✅ go build ./... clean |
| sentry | ✅ go build ./... clean |
| protocol | ✅ go build ./... clean |

### Vet
| Module | Result |
|--------|--------|
| nexus | ✅ go vet ./... clean |
| client | ✅ go vet ./... clean |
| sentry | ✅ go vet ./... clean |
| protocol | ✅ go vet ./... clean |

### Tests (all pass)
| Module | Count | Slowest |
|--------|-------|---------|
| nexus | 78 packages, all ok | deca (48.4s), turbo (23.0s), execintelligence (8.5s) |
| client | 1 package, ok | omegavps (4.2s) |
| sentry | 1 package, ok | agent (77.6s) |
| protocol | 1 package, ok | (0.8s) |

### Coverage (nexus only, 26.0% total)

| Tier | Packages | Coverage |
|------|----------|----------|
| ≥90% | kgraph (100%), genome (97.8%), scheduler (97.8%), digitaltwin (96.3%), gpumanager (96.4%), knowledgefabric (95.2%), execintelligence (94.8%), livingcap (93.9%), cognitive (93.1%), secegn (91.1%) | Excellent |
| 70-89% | autonomy (88.2%), blueprint (88.9%), evolution (86.7%), fabrickernel (83.7%), executor (83.3%), capability (80.2%), intent (80.0%), ztp (80.1%), autoscaler (77.2%), healing (76.9%), dkm (74.9%), predictor (72.4%), validate (71.8%) | Good |
| 50-69% | multiagent (69.1%), output (65.8%), turbo (64.4%), universalcomputefabric (63.6%), tracing (62.5%), apipublish (61.0%), audit (55.9%), passive (55.7%) | Medium |
| 20-49% | lifecycle (51.7%), security (46.5%), optimizer (44.3%), auth (39.6%), wireguard (38.3%), provider (37.1%), deca (35.3%), metrics (31.5%), inference (29.5%), market (29.0%), hermes (26.6%), federated (24.3%), semanticmemory (24.8%), hypervisor (22.5%), fleet (22.7%) | Low |
| <20% | dashboard (20.0%), notebook (20.7%), workload (19.1%), adaptivetransport (19.0%), objectfabric (16.5%), backup (15.5%), treeml (1.7%), cmd/server (1.7%), mount (1.9%), datalocality (1.3%), policy (1.3%), tunnel (1.1%), controller (1.0%), netfabric (0.9%), storage (0.8%), cmd/fabric (0.6%), executioncognition (0.6%), bot (0.6%), consensus (2.7%), lb (2.5%), overlay (2.8%), hybridstate (2.8%), traceui (2.7%), virtual (2.5%), vnc (2.0%), gossip (4.8%), events (5.0%), capsule (4.4%), distributedfabric (2.1%) | Critical |

### CWD SQLite Pollution
- **1,164 database files** (.db, .db-wal, .db-shm) in workspace
  - nexus/: 1,144 files
  - bin/: 20 files
- Multi-instance test runs on ports 9090-9193 left DBs behind

### Code Quality Issues (measured)

| Issue | Count/Status |
|-------|-------------|
| dummyNetAddr / dummyAddr | ❌ Not found (cleaned in prior session) |
| log.Fatalf in production path | ❌ 14 in server/main.go |
| os.Exit(1) in runtime path | ❌ 15+ in fabric/main.go |
| InsecureSkipVerify production | ❌ 6 sites (client, fabric, virtual/bandwidth, sentry/edge_cache) |
| Token in URL query param | ❌ edge_cache.go:319 `/api/download/resolve?token=` |
| Monolith line counts | server/main.go: 7512, fabric/main.go: 4028, sentry/agent: 2735 |
| test package mocks | ❌ mockEvolution, mockTwin, etc. in test files exist |
| Placeholder comments | ❌ inference.go:254 "ExternalBackend is an explicit plugin placeholder" |

### Trust Score
- Current: **93** (decremented from 97 due to unresolved prior violations + token still in URL)
- Prior false claims: 6 logged

---

## Top 5 Blockers for LOOP 1 (Runtime Survival)

### B1 — CWD SQLite Pollution (CRITICAL)
**1144 DB files** in nexus/, 20 in bin/. Tests create DBs relative to CWD on port numbers. Multi-instance → SQLITE_BUSY. No NEXUS_DATA_DIR enforcement.
**Fix required:** Centralize all DB paths under `NEXUS_DATA_DIR` env var; `t.TempDir` in tests; prevent CWD DB creation.

### B2 — Monolith main.go Death (HIGH)
**3 monoliths (7512 + 4028 + 2735 lines)** — 14 log.Fatalf + 15+ os.Exit(1) in runtime paths. One panic kills entire Core.
**Fix required:** Extract handlers/services; use slog with recover(); replace runtime fatals with graceful degradation.

### B3 — InsecureSkipVerify Everywhere (HIGH)
**6 production paths** skip TLS verification. Client, fabric CLI, virtual/bandwidth, sentry edge_cache. Token still in query param on download path.
**Fix required:** Remove SkipVerify from production defaults; move token from URL to header for download API.

### B4 — deca/docker Test Flake (MEDIUM)
`deca` tests pull real Docker images (`image1:latest`). Passes locally if Docker available; fails in CI/no-docker env. 48s test time.
**Fix required:** Use `httptest` + sandbox mocks for unit tests; skip Docker-dependent tests when Docker unavailable.

### B5 — Coverage 26% vs 90% Rule (HIGH)
**26% total coverage.** 20+ packages under 5%. cmd/server: 1.7%, cmd/fabric: 0.6%, executioncognition: 0.6%, storage: 0.8%, policy: 1.3%.
**Fix required:** Add integration tests for critical paths (sessions, auth, fleet, workload); target 50% before claiming production-ready.

---

## LOOP 0 Conclusion

**Global Exit Criteria: NOT MET**
- All builds/tests pass ✅
- Baseline numbers on disk ✅
- 26% coverage ❌
- 1,164 CWD DB files ❌
- 14 log.Fatalf + 15 os.Exit ❌
- TLS/security holes ❌
- Monolith architecture ❌

**Truth established. Ready for LOOP 1.**
