# Keywords & Tags — Project Inventory

> Generated from grep analysis of the Fabric codebase.
> Last updated: 2026-07-15

---

## 1. NPM Package Keywords

### `@omega-vps/fabric` (`npm-package/package.json`)

```json
"keywords": ["vps", "mesh", "nexus", "fabric", "omega-vps"]
```

### `@fancide/fabric` (`packages/fabric-cell/package.json`)

```json
"keywords": ["fabric", "fancide", "cell", "compute", "distributed", "vps"]
```

| Keyword | `@omega-vps/fabric` | `@fancide/fabric` | In Go Source? |
|---|---|---|---|
| fabric | ✅ | ✅ | ✅ ~120 files |
| vps | ✅ | ✅ | ✅ ~10 files |
| nexus | ✅ | ❌ | ✅ ~80 files |
| omega-vps | ✅ | ❌ | ✅ ~12 files |
| mesh | ✅ | ❌ | ✅ ~5 files |
| orchestration | ✅ | ❌ | ❌ 0 files |
| fancide | ❌ | ✅ | ❌ 0 files |
| cell | ❌ | ✅ | ✅ ~5 files |
| compute | ❌ | ✅ | ✅ ~3 files |
| distributed | ❌ | ✅ | ✅ ~2 files |

**Finding:** `orchestration` and `fancide` are npm-only — they exist nowhere in Go source code.

---

## 2. MCP Wiki Tool Tag Schemas

Three MCP tools use tags for categorizing project knowledge.

### 2.1 `wiki_query` — Search

| File | `mcps/t/tools/wiki_query.json` |
|---|---|
| Description | "Search across all wiki pages by keywords and tags" |
| `tags` field | `string[]`, optional |
| `keywords` mention | ✅ in human description only — not a formal schema field |

### 2.2 `wiki_ingest` — Create/Append Page

| File | `mcps/t/tools/wiki_ingest.json` |
|---|---|
| Description | "Process knowledge into wiki pages" |
| `tags` field | ✅ **Required**, max 20 tags, 50 chars each |
| `keywords` mention | ❌ |

### 2.3 `wiki_add` — Quick-Add Page

| File | `mcps/t/tools/wiki_add.json` |
|---|---|
| Description | "Quick-add a wiki page. Simpler than wiki_ingest" |
| `tags` field | `string[]`, optional |
| `keywords` mention | ❌ |

### Shared Category Enum (all 3 tools)

```
architecture, decision, pattern, debugging,
environment, session-log, reference, convention
```

---

## 3. Go Source Keyword Frequency

| Keyword | `.go` file hits | Key Locations |
|---|---|---|
| fabric | ~120 | Package names, CLI (nexus/cmd/fabric), .fabric directory constant, import paths |
| nexus | ~80 | Core server ID, package import paths, CLI args |
| omega-vps | ~12 | Go module import paths (nexus/go.mod, sentry/go.mod, etc.) |
| vps | 10 | Import paths in `omega-vps/...`, CLI output (sentry/cmd/client), protocol enums |
| mesh | ~5 | Config comments ("Peer mesh"), config fields in server code |
| orchestration | 0 | **Only in npm-package/package.json** |

---

## 4. Architecture Flow

```
                        NPM PUBLISH
                             │
           ┌─────────────────┴─────────────────┐
           │                                   │
   @omega-vps/fabric                   @fancide/fabric
   keywords: [vps, mesh, nexus,         keywords: [fabric, fancide,
              mesh, nexus, fabric,                cell, compute,
              omega-vps]                          distributed, vps]
           │                                   │
           └─────────────────┬─────────────────┘
                             │
                     ┌───────▼───────┐
                     │   Go Source   │
                     │  (runtime)    │
                     │               │
                     │ fabric ~120   │
                     │ nexus ~80     │
                     │ omega-vps ~12 │
                     │ vps ~10       │
                     │ mesh ~5       │
                     └───────┬───────┘
                             │
                    ┌────────▼────────┐
                    │  MCP Wiki Tools │
                    │                 │
                    │ wiki_query      │
                    │ wiki_ingest     │
                    │ wiki_add        │
                    │                 │
                    │ tags: string[]  │
                    │ categories: enum│
                    └─────────────────┘
```

---

## 5. Key Findings

1. **`orchestration` is npm-only** — appears in `@omega-vps/fabric` package.json but nowhere in Go code. This aligns with `GOAL.md` which states "Fabric is **not** a... cloud orchestrator."

2. **`keywords` is not a formal schema field** — it appears only in the human-readable description of `wiki_query`. The actual field is `tags`.

3. **Tags are required for ingest** — `wiki_ingest` requires `tags` (max 20, 50 chars each) but they're optional for `wiki_query` and `wiki_add`.

4. **Package keywords are divergent** — the two npm packages share only `fabric` and `vps` as common keywords. Consider aligning them for discoverability.
