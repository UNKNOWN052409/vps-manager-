# Pre-Work Checklist (§10.1) — Full Rule.md Fix Plan

## Current State (Pre-Audit)
- Trust Score: 98 (2 false claims)
- Sentry coverage: 12.7% | Turbo coverage: 33.8%
- Vault: empty (no test results, no audit reports)
- Ceiling: swarming downloader exists, but NO QUIC/WebRTC/BBR

## Plan

### Phase 1: §5 + §6 — Coverage ≥ 90% + Self-Testing (HIGHEST PRIORITY)
- [ ] Write comprehensive sentry agent tests (all 50 uncovered functions)
- [ ] Write turbo swarming ceiling tests (QUIC/WebRTC/BBR gap documented)
- [ ] Run all 5 self-tests: functional, performance, security, reliability, production

### Phase 2: §9 — Vault Population
- [ ] Push test results to `vault/verification/sentry/`
- [ ] Push benchmark results to `vault/verification/nexus/`
- [ ] Update verification tags

### Phase 3: §1 + §8 — Ceiling Audit & Fix
- [ ] Document exact gaps vs world ceiling (QUIC/WebRTC/BBR/Erasure Coding)
- [ ] Implement ceiling-level features OR document as known gaps with timeline

### Phase 4: §10 — Workflow Enforcement
- [ ] Document pre-work/post-work checklists
- [ ] Trust score verification
