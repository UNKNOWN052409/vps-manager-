---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 93
date: 2026-07-11
loop: 1
---

# LOOP 1 — Runtime Survival (dual-Core proof + state root)

## Pass criteria
1. `NEXUS_DATA_DIR` required (no CWD default)
2. Two isolated Cores on different ports/data dirs healthy
3. No CWD DB pollution
4. deca tests green without fake images
5. Passive/kernel/optimizer state prefer `NEXUS_DATA_DIR`

## Evidence this session

### Missing data dir fails fast
```
EXIT=1
ERR=NEXUS_DATA_DIR environment variable is required — set to a dedicated data directory
    (e.g., /var/lib/fabric or ./data). Using CWD is forbidden...
```

### Dual Core smoke (real processes)
| Core | Port | Data dir | Alive | Health |
|------|------|----------|:-----:|--------|
| A | 19091 | `%TEMP%\fabric-loop1-coreA` | yes | **200** `{"status":"ok","nexus_id":"nexus-19091",...}` |
| B | 19092 | `%TEMP%\fabric-loop1-coreB` | yes | **200** `{"status":"ok","nexus_id":"nexus-19092",...}` |

| Metric | Value |
|--------|------:|
| DBs under Core A data dir | 4 |
| DBs under Core B data dir | 4 |
| DBs in process CWD | **0** |

Env used: `NEXUS_DATA_DIR`, `NEXUS_PORT`, `NEXUS_AUTH_TOKEN`, `NEXUS_DISABLE_TLS=true`, `FABRIC_ALLOW_INSECURE_CORE=true`, `NEXUS_IS_PRIMARY=true`.

### Code fix this session
- `fabricStateBase()` — passive / kernel / optimizer state prefer `NEXUS_DATA_DIR` (then `FABRIC_STATE_DIR`, never CWD)

### Prior LOOP 1 items (already in tree)
- `dbPath` under `NEXUS_DATA_DIR`
- deca `requireDocker` + real alpine/ubuntu images
- fleet tests `t.TempDir`

## LOOP 1 EXIT
**COMPLETE** for survival criteria.  
**Not claimed:** panic isolation across all goroutines, monolith split, slog everywhere.

## Organism delta
**Y (small)** — Core can run multi-instance without SQLite CWD corruption; control plane survival prerequisite for one computer.
