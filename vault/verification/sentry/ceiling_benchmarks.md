# Sentry Ceiling Benchmarks

## Domain: Distributed VPS Agent + Bandwidth Aggregation

### World Ceiling References

| Domain | Ceiling | Source |
|--------|---------|--------|
| **Agent Self-Update** | Signed binary transparency + hash pinning | TUF / The Update Framework |
| **Watchdog Process** | systemd restart=always / health checks | systemd docs |
| **Edge Cache** | Varnish / Nginx CDN edge (LRU, RAM, hit-rates) | Varnish architecture |
| **HTTP Range** | Nginx sendfile + thread pools | RFC 7233, Nginx docs |
| **Bandwidth Aggregation** | BitTorrent multi-source swarming | Cohen 2003 |
| **Transport** | QUIC/HTTP3 + BBR | RFC 9000, Google BBR paper |
| **NAT Traversal** | WebRTC ICE/STUN/TURN | RFC 8445, pion/webrtc |

### Sentry Ceiling Targets

| Component | World Ceiling | Current | Gap |
|-----------|--------------|---------|-----|
| `doSelfUpdate` | Signed binary + hash verification | Raw HTTP download + size check | Medium |
| `doDeployWatchdog` | systemd unit + health checks | Static binary download | Low |
| Edge cache | Varnish (LRU, hit-rates, CDN) | Basic file cache | High |
| Range serving | sendfile + zero-copy | Sequential read/write | Medium |
| WebSocket | QUIC/HTTP3 | HTTP/1.1 WS | High |
| Coverage | ≥90% | 40.8% | Critical |

### Coverage History

| Date | Coverage | Change |
|------|----------|--------|
| 2026-07-09 | 8.3% | Baseline |
| 2026-07-10 (early) | 35.4% | +27.1% (WS tests) |
| 2026-07-10 (mid) | 37.8% | +2.4% (storage handler tests) |
| 2026-07-10 (current) | 40.8% | +3.0% (edge cache util tests) |
| Target | ≥90% | Gap: 49.2% |
