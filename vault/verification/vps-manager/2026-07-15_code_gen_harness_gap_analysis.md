# Code Gen Harness — Gap Analysis

**Date:** 2026-07-14
**Methodology:** Systematically compares current `ml-engine/serve/` architecture (Neuroplastic+Metalania+Amaranth) against requirements for an open-code code generation harness.

---

## Dimension 1: Prompt Engineering Optimization

| Aspect | Current (ML Inference) | Required (Code Gen) | Gap |
|--------|----------------------|---------------------|-----|
| Input type | Numeric feature vectors | Natural language prompts | 🔴 9/10 |
| Output type | Scalar/vector predictions | Structured code diffs | 🔴 9/10 |
| Prompt templates | None (raw input processed directly) | Task-specific templates (bugfix, feature, test, doc) | 🔴 10/10 |
| Template versioning | Not tracked | Must preserve + update per expert | 🔴 10/10 |
| Prompt optimization | No optimization | Dynamic template selection via Amaranth routing | 🔴 10/10 |

**Evidence:** `ceiling_arch.py` line 212 `infer()` — takes `input_data: Any`, routes through Amaranth. No prompt template layer exists. No concept of "task type" for code gen.

**Fix:** New Layer 3 (PromptOptimizer) with AmaranthEngine experts per code task type.

---

## Dimension 2: Multi-Turn Context Management

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Conversation history | None | Must maintain across turns | 🔴 10/10 |
| Context window | Not tracked | Must budget tokens per model | 🔴 10/10 |
| Token counting | Not implemented | Count prompt + response tokens | 🔴 10/10 |
| Context pruning | None | Trim low-value context when near limit | 🔴 10/10 |
| Drift-based tuning | Metalania tracks model drift | Use drift to expand/shrink context | 🔴 9/10 |

**Evidence:** `metalania.py` line `observe_model()` — tracks drift scores for ML models, not for code gen outputs. No token count or context window logic anywhere.

**Fix:** New Layer 2 (ContextEngineer) using Metalania drift detectors mapped to context window size.

---

## Dimension 3: Output Verification / Quality Scoring

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Output scoring | Accuracy (1.0 default) | Code quality score (0-1) | 🔴 10/10 |
| Syntax check | Not applicable | AST parse validation | 🔴 10/10 |
| Hallucination detection | None | Pattern match for undefined vars, broken imports | 🔴 10/10 |
| Retry trigger | None | Score < threshold -> retry via half-open | 🔴 10/10 |
| Execution feedback | Not applicable | Compiler/test output as score | 🔴 10/10 |

**Evidence:** `amaranth.py` Expert `performance["accuracy"]` — always initialized to 1.0, never meaningfully updated for code output quality.

**Fix:** New Layer 5 (OutputVerifier) with AST parse + pattern match + retry loop.

---

## Dimension 4: Rate Limit Auto-Recharge

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Rate limit tracking | None | Monitor tokens/min, requests/min | 🔴 10/10 |
| Key rotation | None | Pool of API keys, rotate on 429 | 🔴 10/10 |
| Fallback chain | None | remote → remote → local | 🔴 10/10 |
| Token caching | Neuroplastic budget history | Cache identical prompt results (TTL) | 🔴 10/10 |
| Exponential backoff | None | With jitter, priority-aware | 🔴 10/10 |

**Evidence:** `neuroplastic.py` `BudgerRecord` tracks CPU budget, not token quotas. No concept of API rate limits exists.

**Fix:** New Layer 7 (RechargeManager) with key pool, caching, fallback chain.

---

## Dimension 5: Model Rotation / Failover

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Model redundancy | Single model per expert | Multiple backends per model (plan A/B/C) | 🔴 10/10 |
| Circuit breaker | ✅ Implemented in Expert | Same pattern, applied to LLM calls | 🔴 2/10 |
| Health check | Per-expert latency only | Model response validation + latency | 🔴 8/10 |
| Auto-failover | None | Switch backend on circuit open | 🔴 10/10 |

**Evidence:** `amaranth.py` `CircuitBreaker.call()` — pattern exists but only applied to Expert.predict(), not backends.

**Fix:** Layer 4 (ModelExecutor) reuses existing CircuitBreaker for backend failover.

---

## Dimension 6: Token Budget Allocation

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Budget concept | CPU budget (ms) | Token budget (input + output tokens) | 🔴 10/10 |
| Per-model budget | ✅ Per-model CPU budget | Per-code-task token budget | 🔴 8/10 |
| Priority ordering | ✅ Priority-based | Same, but for token allocation | 🔴 6/10 |
| Load-based throttling | ✅ CPU load threshold | Rate-limit-aware throttling | 🔴 9/10 |

**Evidence:** `neuroplastic.py` `cpu_budget_ms` — measures milliseconds, not tokens. The priority system and load-based throttling patterns are reusable but need reparameterization.

**Fix:** Layer 1 (InputRouter) repurposes NeuroplasticAllocator for token budget.

---

## Dimension 7: Code Diff Generation

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Output format | Raw prediction (scalar/vector) | Structured JSON diff | 🔴 10/10 |
| File path detection | None | Parse file path from LLM output | 🔴 10/10 |
| Line-level edits | None | Start_line, end_line, content | 🔴 10/10 |
| Create/modify/delete | None | Three action types | 🔴 10/10 |
| Syntax-validated diff | None | Validate AST before returning | 🔴 10/10 |

**Evidence:** No diff generation code exists anywhere in `ml-engine/serve/`. All existing models output numerical predictions.

**Fix:** New Layer 6 (DiffGenerator) with difflib-based parser.

---

## Dimension 8: Error Recovery / Retry Logic

| Aspect | Current | Required | Gap |
|--------|---------|----------|-----|
| Retry on model error | None | Automatic retry on 429/5xx | 🔴 10/10 |
| Retry on low quality | None | Retry if OutputVerifier score < threshold | 🔴 10/10 |
| Backoff strategy | None | Exponential with jitter | 🔴 10/10 |
| Max retry limit | None | Configurable per task | 🔴 10/10 |
| Circuit breaker integration | ✅ For Expert.predict() | For LLM backends | 🔴 4/10 |

**Evidence:** Circuit breaker exists in `amaranth.py` but is only wired into `Expert.predict()`. No retry loop or backoff exists.

**Fix:** Layer 4 (ModelExecutor) retry loop via circuit breaker half-open, reused from amaranth.py.

---

## Summary Table

| # | Dimension | Gap Score | In Scope? | Priority | Depends On |
|---|-----------|-----------|-----------|----------|------------|
| 1 | Prompt optimization | 🔴 10/10 | ✅ L3 | High | Amaranth experts |
| 2 | Context management | 🔴 10/10 | ✅ L2 | High | Metalania drift |
| 3 | Output verification | 🔴 10/10 | ✅ L5 | High | AST parsing |
| 4 | Rate limit recharge | 🔴 10/10 | ✅ L7 | High | Key storage |
| 5 | Model rotation/failover | 🔴 8/10 | ✅ L4 | High | Circuit breaker |
| 6 | Token budget allocation | 🔴 8/10 | ✅ L1 | High | Neuroplastic repurpose |
| 7 | Code diff generation | 🔴 10/10 | ✅ L6 | High | difflib |
| 8 | Error recovery/retry | 🔴 9/10 | ✅ L4+L5 | High | Circuit breaker |

**Average gap:** 9.4/10 — Current architecture provides the abstractions (budget, drift, experts, circuit breaker) but needs a new domain-specific layer for code gen.

### What Reuses From Current Architecture

| Component | Reuse % | How |
|-----------|---------|-----|
| NeuroplasticAllocator | 60% | Repurpose cpu_budget_ms → token_budget. Keep priority + load logic. |
| MetalaniaLearner | 60% | Repurpose drift detection → code quality drift, context window tuning. |
| AmaranthEngine | 80% | Experts for code tasks (bugfix/feature/refactor/test/doc) instead of ML domains. |
| CircuitBreaker | 90% | Reuse directly for backend failover. Add retry loop wrapper. |
| Expert (class) | 70% | Add prompt_template field, warmup_payload for code gen. |
| Batcher | 0% | Code gen is not batchable — each request is unique. |

---

*Caveat: Gap scores are estimates based on source code analysis, not production testing. Current architecture was designed for ML inference serving (TFT, autoencoder, WAF, CatBoost) — repurposing for code generation requires new domain logic in layers 1-7.*
