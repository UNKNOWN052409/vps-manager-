# Sentry Ceiling Benchmarks

## Domain: Distributed VPS Agent + Bandwidth Aggregation

### World Ceiling References

| Domain | Ceiling | Source |
|--------|---------|--------|
| **Agent Self-Update** | GitHub Actions / signed binary transparency | TUF / The Update Framework |
| **Watchdog Process** | systemd restart=always / supervisord | systemd docs |
| **Edge Cache** | Varnish / Nginx / CDN edge caching | Varnish architecture |
| **HTTP Range Serving** | Nginx range caching, CDN edge servers | RFC 7233 |
| **Bandwidth Aggregation** | BitTorrent multi-source swarming + mTCP | BitTorrent paper (Cohen 2003) |
| **Transport** | QUIC/HTTP3 + BBR congestion control | RFC 9000, Google BBR |

### Current Gaps

| Function | World Ceiling | Current | Gap |
|----------|--------------|---------|-----|
| `doSelfUpdate` | Signed binary transparency + hash verification | Raw HTTP download with size check | Medium |
| `doDeployWatchdog` | systemd restart=always + health checks | Static binary download | Low |
| Edge cache | Varnish-level caching (LRU, hit rates, CDN) | Basic file caching | High |
| Range serving | Nginx sendfile + thread pools | Sequential read + write | Medium |
| WebSocket transport | QUIC/HTTP3 | HTTP/1.1 WebSocket | High |
| Multi-source download | BitTorrent piece selection + swarming | Single-node sequential | Critical |

### Coverage Targets

| Package | Current | Target | Status |
|---------|---------|--------|--------|
| `sentry/cmd/agent` | 40.8% | ≥90% | ❌ Gap: 49.2% |
| `nexus/internal/turbo` | 33.8% | ≥90% | ❌ Gap: 56.2% |
