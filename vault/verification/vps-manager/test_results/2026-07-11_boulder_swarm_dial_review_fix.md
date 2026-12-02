---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 93
date: 2026-07-11
---

# Boulder continue: swarm dial + review fixes

## Council skill
Already installed at `~/.claude/skills/llm-council` and project `.claude/skills/llm-council`.  
Trigger: `council this` / `pressure-test this`.

## What shipped this pass

### Swarm = same transport brain as Downloader
- `SwarmingDownloader.Transport` + `CoreID`
- `fetchFromNode` uses shared `dialPathOrder` + `observeDial`
- Swarm rank uses dial multiplier only when `plan.Measured`

### Real metrics (honest)
- `observeDial` records wall-clock + bytes + success/fail
- Bulk transfer (>64KB) does **not** poison RTT score
- Only **proxy** and **websocket** are implemented/recorded

### Code review fixes (HIGH from reviewer)
| Issue | Fix |
|-------|-----|
| Tunnel/relay/WG as fake dials | Removed from cold plan and fetch switch |
| Cold Score 0.1 synthetic | Cold plan Score=0, Measured=false; rankers skip |
| DirectTCP alias theater | Mapped to proxy; not distinct backend |
| Ceiling claims in comments | Removed from swarm / engine / rarest-first / others |

### Evidence
```
go test adaptivetransport → PASS
go test turbo → PASS (~22s)
go build cmd/server → PASS
BenchmarkDialPathOrder_WithTransport ~317 ns/op
```

## Ceiling gate (rule.md)
| Claim | Status |
|-------|--------|
| This slice production-ready world-best multipath | **FALSE** |
| Mock-free implemented paths | ✅ proxy + websocket only |
| Full AIR ceiling | **FALSE** (~25–30% organism) |
| Coverage ≥90% | **FALSE** |

## Remaining (next boulder)
1. Real TCP/QUIC/WG dials when implemented — then re-enable types
2. Probe RTT separate from bulk transfer (connect timing)
3. Wire SwarmingDownloader into server download path if not already
4. Coverage campaign
