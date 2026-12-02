# Council Question: Highest-Leverage Ceiling-Level Fix

## Context
Fabric by Fancide is a Universal Compute OS — 705 Go source files across 6 modules (nexus, sentry, client, protocol, chaos/harness, scale_test). It orchestrates distributed compute across VPS, home PCs, cloud, and edge.

## Current State
- 76+ packages all build clean, all tests pass
- ChunkScheduler coverage: 0% → 94-100% (just fixed)
- Turbo overall coverage: 56.4% → 64.3% (in progress)
- Sentry tests: all passing
- Nexus avg coverage: 41.7%

## The Highest Gaps
1. **Security**: Token exposed in WebSocket URL query param (instead of Authorization header)
2. **Production**: 142 `log.Printf` calls instead of structured `log/slog`
3. **Coverage**: 30+ packages below 50% coverage (need 90%+ per rule.md §5.1)
4. **Performance**: 0 benchmarks exist
5. **OWASP**: 2/10 checked

## Decision
Which ONE gap, if fixed to ceiling level right now, gives the most leverage for the rest of the system? Where should I invest the next hour?
