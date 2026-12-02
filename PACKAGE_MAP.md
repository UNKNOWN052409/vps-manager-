# Package Name Map

Internal package names reflect Fabric's evolution from an earlier architecture.  
These names are **kept for backward compatibility** so existing imports, configs, and
plugins continue to work.

## Legacy Name → Current Role

| Legacy Package | Current Role | Why the name is misleading |
|---|---|---|
| `cognitive/` | Passive plan scheduler | Not AI or cognitive — deterministic cost/time/cache scoring |
| `execintelligence/` | Passive execution planner | Not AI — ranks candidates from structured observations + EWMA |
| `adaptivetransport/` | Multi-path transport | Dynamic path selection, not a routing protocol |
| `inference/` | Offline rule engine / TreeML | Not neural inference — GBDT ensemble for prediction |
| `predictor/` | EWMA-based forecast | Not ML — sliding-window statistical forecast |
| `autonomy/` | Self-management loop | Not autonomous AI — rule-based decision loop |
| `genome/` | Workload signature store | Not biological — execution trace fingerprints |
| `federated/` | Weighted aggregation | Not ML federated learning — weighted averaging across nodes |
| `livingcap/` | Live capability graph | Operational state tracking, not AI |

## Migration Plan

1. All current package names stay until the next major version bump.
2. New code should use names that describe what the package does (e.g., `planner`, `scorer`, `transport`, `forecast`).
3. A future major version may create aliasing packages at old import paths.

## Why Not Rename Now

- Every rename breaks `git blame`, `go doc`, IDE references, and configuration files.
- Renames with aliasing (`type OldName = NewName`) add maintenance overhead with no behavioral benefit.
- The team / contributors already know the current names.

Plan.md section 3 (Vocabulary) defines the correct product-facing terms.
