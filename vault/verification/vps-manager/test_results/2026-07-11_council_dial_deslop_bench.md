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

# Council + Dial Wire + Deslop + Benchmarks

## Skill install (LLM Council)

| Path | Status |
|------|--------|
| `~/.claude/skills/llm-council/SKILL.md` | installed |
| `~/.grok/skills/llm-council/SKILL.md` | installed |
| `repo/.claude/skills/llm-council/SKILL.md` | installed |
| Source | https://github.com/aiwithremy/claude-skills-llm-council |

**Usage:** say `council this` / `pressure-test this` / `war room this` in Claude/Grok sessions.

## Council verdict (session priority)

| Advisor | Signal |
|---------|--------|
| Contrarian | Cannot hit full ceiling in one session; coverage ~26% fails rule §5 |
| First Principles | Close **act leg**: RecommendDial must carry real bytes |
| Expansionist | Route intelligence compounds if hotpath learns |
| Outsider | One vertical slice + acceptance criteria; park cosmetics as secondary |
| Executor | Wire turbo → tests → deslop sentry → benches → vault |

**Recommendation executed:** Wire dial into turbo first; deslop sentry; measure; **do not claim ceiling**.

## Implementation

### Dial hotpath
- `turbo.Downloader` fields: `Transport *adaptivetransport.Engine`, `CoreID`
- `dialPathOrder` / `fetchViaPath` / `recordDial` — RecommendDial order + fallbacks
- `rankCandidates` multiplies score by dial quality
- Server download handlers inject `adaptiveTransport` + `nexusID`
- API: `GET /api/transport/dial?from=&to=`
- best-path falls back to DialPlan when no PathRecord

### Deslop
- Sentry agent/client/watchdog: emoji stripped (0 remaining emoji hits)
- turbo swarm header: removed "ceiling-level / world ceiling" marketing

### Tests
```
go test -count=1 ./internal/turbo/ ./internal/adaptivetransport/ → PASS
go build ./cmd/server → PASS
```

### Benchmarks (real, this machine)
| Bench | ns/op | B/op | allocs |
|-------|------:|-----:|-------:|
| RecommendDial_Cold | 87 | 176 | 2 |
| RecommendDial_Measured | 354 | 256 | 8 |
| DialPathOrder_WithTransport | 308 | 288 | 8 |
| RankCandidates_WithTransport (32 cells) | 20042 | 25116 | 266 |

## Ceiling check (rule.md honest)
| Gate | Status |
|------|--------|
| Mock-free | ✅ this slice |
| Tests pass | ✅ |
| Benchmarks exist | ✅ this slice |
| Coverage ≥90% critical whole Core | ❌ still ~26% global |
| World-best / ceiling AIR | **FALSE** |
| Intent-only full UX | ❌ partial |
| Multi-cell chaos measured | ❌ open |

## Organism delta
**Y** — move-bytes path now consults Adaptive Transport and records success/failure. Not a full multipath internet fabric yet.

## Next loop (not done)
1. Live multi-cell download with RecordPath from real RTT probes
2. Wire swarm.go fetchFromNode same dial order
3. Coverage campaign auth/fleet/intent
4. Continual deslop rest of nexus packages
