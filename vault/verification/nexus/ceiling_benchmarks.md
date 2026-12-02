---
verified: false
ceiling_level: false
mock_free: true
real_data: true
self_tested: in_progress
production_grade: false
trust_score: 98
---

# Ceiling Benchmarks — Fabric/VPS Manager (Nexus Core)

## Domain: Distributed VPS Orchestration System

### Ceiling Audit Status (2026-07-10)
- **Trust score:** 98/100 (2 false claims logged)
- **Sentry coverage:** 35.4% (target: 90%)
- **Turbo coverage:** 33.8% (target: 90%)
- **§4 compliance (no AI billing):** ✅
- **§2 compliance (no mocks):** ✅
- **§3 compliance (real data):** ✅

### World Ceiling References

| Domain | Ceiling | Source |
|--------|---------|--------|
| **Distributed Download** | BitTorrent (multi-source swarming, piece selection) | BitTorrent paper (Cohen) |
| **Transport** | QUIC/HTTP3 + BBR congestion control | RFC 9000, Google BBR paper |
| **NAT Traversal** | WebRTC ICE/STUN/TURN with pion/webrtc | RFC 8445, pion docs |
| **Erasure Coding** | Reed-Solomon / Raptor codes for failure recovery | Raptor RFC 5053 |
| **Mesh Networking** | Tailscale / WireGuard-based mesh | Tailscale engineering blog |

### Ceiling Target Metrics

| Metric | World Ceiling | Current | Gap |
|--------|--------------|---------|-----|
| Download speed (single node) | Wire: ~1Gbps | ~100Mbps (WS base64) | ~10x |
| Download speed (multi-source) | Aggregated: ~10Gbps (8 nodes × 1Gbps) | ~500Mbps (direct proxy) | ~20x |
| Failure recovery | Erasure-coded: reconstruct from 50% blocks | Sequential retry | ~100x |
| Transport | QUIC/HTTP3 (0-RTT, no head-of-line) | HTTP/1.1 WebSocket | ~3x |
| NAT traversal | WebRTC ICE (works behind 95% NATs) | Direct TCP only | ~∞ |
| Test coverage | ≥90% | 35% sentry, 34% turbo | ~2.5x |

### Current False Claims Log
See `vault/punishment/false_claims_log.md`
