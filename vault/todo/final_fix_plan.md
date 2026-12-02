# Rule.md Compliance — Final Fix Plan

## Current Status
- §0 ZERO TRUST: ✅ No mocks. But low coverage = not trusted.
- §1 CEILING: ❌ Current solution 2-5x WS but NOT ceiling (QUIC/BBR/WebRTC missing)
- §2 NO MOCKS: ✅ Verified by scan — zero forbidden patterns
- §3 REAL DATA: ✅ All tests use real data
- §4 BILLING: ✅ No unauthorized AI/API calls
- §5 §5.1 COVERAGE: ❌ 37.8% → Need 90%
- §6 SELF-TEST: ❌ Performance/security/reliability tests missing
- §7 FALSE CLAIMS: ✅ Logged, trust=98
- §8 CEILING AUDIT: ✅ Audit done but gaps not all fixed
- §9 VAULT: ❌ Missing gap_analysis.md for sentry/nexus, references/
- §10 WORKFLOW: ❌ Post-work checklist incomplete

## Execution

### Phase 1: Coverage — Drive sentry from 37.8% → 90% (or as close as physically possible)
Target every uncovered function:
1️⃣ doShutdown — can't test (os.Exit). Accept as untestable.
2️⃣ optimize — test with real distro detection
3️⃣ deployWatchdog — test with real HTTP server
4️⃣ selfUpdate — test with real HTTP server
5️⃣ Agent lifecycle tests via httptest WS server
6️⃣ Edge cache — test utility functions (resolve, originMeta, objectPath)

### Phase 2: Vault — Create missing structure
### Phase 3: Self-testing — Run all 5 test categories
### Phase 4: Final verification — 100% rule.md compliance
