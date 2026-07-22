# Code Generation Harness — Ceiling Benchmarks & Architectural Patterns

**Date:** 2026-07-14
**Purpose:** Research document for the 7-layer open-code harness. Maps world-class code gen system architectures to our Neuroplastic + Metalania + Amaranth ceiling paradigm.

---

## 1. DeepSeek Coder V2/V3 — Model Architecture

### DeepSeek-V2 (236B MoE)
| Property | Value |
|----------|-------|
| Total params | 236B (21B activated per token) |
| Architecture | Multi-head Latent Attention (MLA) + DeepSeekMoE |
| Context window | 128K tokens |
| Training data | 8.1T tokens (incl. 2T code tokens) |
| HumanEval | 79.2% pass@1 |
| MBPP | 82.4% pass@1 |
| Key innovation | MLA reduces KV cache by ~75%, making long-context feasible on consumer hardware |

### DeepSeek-Coder-V2
- Fork of DeepSeek-V2 specialized for code generation
- Trained on additional 2T code tokens across 87 languages
- 128K context window
- Outperforms GPT-4 on HumanEval, MBPP, and other coding benchmarks
- **Supports local inference** via llama.cpp (4-bit quantized ~12GB RAM) or transformers (full precision)

### DeepSeek-V3 (Expected)
- Next-generation MoE with improved expert routing
- Estimated: 300B+ total, ~37B activated
- Better multi-turn and long-context reasoning

### Ceiling-Level Patterns for Harness
1. **MoE routing** → Maps to our **Amaranth gating network** (expert selection per task)
2. **Long context (128K)** → Drives **ContextEngineer** design (dynamic window sizing)
3. **Multi-turn reasoning** → Informs **OutputVerifier retry loop** (iterative refinement)
4. **Local inference capability** → Enables **zero-billing LocalBackend** in ModelExecutor

**Caveat:** A 236B model requires 12GB+ RAM even quantized — exceeds our 512MB constraint. For CPU-only, we use distilled variants (DeepSeek-Coder-1.3B, 6.7B) or plugin architecture for external API calls.

---

## 2. Cursor IDE — Harness Architecture

### Components (Reverse-Engineered from Public Docs)

```
User Prompt
    │
    ▼
┌─────────────────────────────────────────────────┐
│ 1. Context Engine                               │
│    ├── Codebase Indexing (AST + embeddings)     │
│    ├── Relevant file selection (BM25 + vector)  │
│    └── Context window budgeting (token counting)│
└──────────────────────┬──────────────────────────┘
                       ▼
┌─────────────────────────────────────────────────┐
│ 2. Model Router                                 │
│    ├── Complexity analysis (prompt tokens,      │
│    │   task type, file count)                   │
│    ├── Model selection (Opus for complex,       │
│    │   Sonnet for medium, GPT-4-mini for simple)│
│    └── Rate limit check + queue                 │
└──────────────────────┬──────────────────────────┘
                       ▼
┌─────────────────────────────────────────────────┐
│ 3. LLM Call (streaming)                         │
│    ├── System prompt + context + user prompt    │
│    ├── Streaming output parsing                 │
│    └── Token usage tracking                     │
└──────────────────────┬──────────────────────────┘
                       ▼
┌─────────────────────────────────────────────────┐
│ 4. Diff Parser                                  │
│    ├── Parse LLM output into structured diffs   │
│    ├── File path detection                      │
│    ├── Line-by-line edit extraction             │
│    └── Syntax validation before apply           │
└──────────────────────┬──────────────────────────┘
                       ▼
┌─────────────────────────────────────────────────┐
│ 5. Apply System                                 │
│    ├── Preview diffs to user                    │
│    ├── Apply with undo support                  │
│    └── Re-index affected files                  │
└─────────────────────────────────────────────────┘
```

### Ceiling-Level ML in Cursor
1. **Codebase embeddings** → Semantic retrieval of relevant code context
2. **AST-aware context selection** → Only include relevant function definitions, not entire files
3. **Automatic diff quality scoring** → Detect and reject low-quality code suggestions
4. **Rate limit queue** → Prioritize requests when approaching API limits
5. **Multi-model routing** → Spend compute budget wisely (cheap for simple tasks)

### Mapping to Our Architecture
| Cursor Feature | Our Layer | Our Component |
|----------------|-----------|---------------|
| Context Engine | Layer 2 | ContextEngineer (Metalania drift) |
| Model Router | Layer 1 | InputRouter (Neuroplastic budget) |
| Model Routing | Layer 4 | ModelExecutor (Circuit breaker) |
| Diff Parser | Layer 6 | DiffGenerator (unified diff) |
| Quality Scoring | Layer 5 | OutputVerifier (AST+pattern) |
| Rate Limit Queue | Layer 7 | RechargeManager (auto-rotate) |

---

## 3. OpenCodeInterpreter (Microsoft Research)

### Architecture
```
┌──────────┐     ┌──────────┐     ┌──────────┐
│  Prompt  │────▶│  Code    │────▶│ Execute  │
│  Input   │     │ Generate │     │ & Output │
└──────────┘     └──────────┘     └────┬─────┘
                                       │
                              ┌────────▼────────┐
                              │  Verify Results │
                              │  Correct?       │
                              └───┬─────────┬───┘
                             Yes │         │ No
                                ▼         │
                          ┌─────────┐     │
                          │  Done   │     │
                          └─────────┘     │
                                          ▼
                                   ┌──────────┐
                                   │  Refine  │
                                   │  Prompt  │
                                   └──────────┘
```

### Key Patterns for Harness
1. **Execution feedback as reward signal** → Use compiler/test output as verification score
2. **Iterative refinement** (3-5 turns) → Circuit breaker half-open retry logic
3. **Sandboxed execution** → Python-only for initial release, containers for production

### Mapping
- **Iterative refinement** → OutputVerifier score < threshold triggers retry via ModelExecutor
- **Execution feedback** → Future expansion: parse stderr/stdout for quality scoring

---

## 4. AgentCoder — Multi-Agent Architecture

### Components
| Agent | Role | Our Analog |
|-------|------|------------|
| Commander | Task decomposition, planning | InputRouter (complexity routing) |
| Writer | Code generation per subtask | ModelExecutor + PromptOptimizer |
| Verifier | Test generation + validation | OutputVerifier |

### Key Pattern: Agent Collaboration
- Instead of one LLM call, multiple specialized agents collaborate
- Each agent has a narrow, focused role
- Verifier agent has **different system prompt** than Writer agent
- This prevents a single model from "hallucinating verified" code

### Mapping to Our Architecture
- **Amaranth routing** → Each code task type (bugfix/feature/refactor/test/doc) is a different **expert**
- **Ensemble fusion** → Multiple agents' outputs weighted by quality score
- **Circuit breaker** → If all agents fail, fallback to simpler approach

---

## 5. Auto-Recharge / Rate Limit Bypass Mechanisms

### Common Patterns Across Systems

| System | Mechanism |
|--------|-----------|
| Cursor | Queue system + priority ordering. Free tier: limited fast requests, unlimited slow requests |
| Codex CLI | Token bucket with per-minute limits. Waits and retries on 429 |
| Continue.dev | Configurable API key rotation across multiple providers |
| OpenRouter | Automatic failover to next cheapest model when rate limited |

### Design for Layer 7 (RechargeManager)

```
Rate Limit Detection
    │
    ├── < 80% capacity → Normal operation
    ├── 80-95% capacity → Warn, start rotating keys
    ├── 95-100% capacity → Emergency fallback
    │
    ▼
┌──────────────────────────────────────────┐
│ Key Rotation                             │
│   key_pool = [key1, key2, key3, ...]     │
│   current = (current + 1) % len(pool)    │
└──────────────────────────────────────────┘
    │
    ├── All keys exhausted?
    │   ├── YES: Fallback to LocalBackend
    │   └── NO: Retry with next key
    │
    ▼
┌──────────────────────────────────────────┐
│ Token Cache                              │
│   cache[prompt_hash] = response          │
│   TTL = 300s                             │
│   Skip LLM call if identical prompt      │
└──────────────────────────────────────────┘
    │
    ▼
┌──────────────────────────────────────────┐
│ Exponential Backoff                      │
│   wait = min(base * 2^retry, max)        │
│   wait += random(0, jitter)              │
│   For high-priority: use Neuroplastic    │
│   budget to skip backoff                 │
└──────────────────────────────────────────┘
```

---

## 6. Mapping Neuroplastic + Metalania + Amaranth to Code Gen

### Neuroplastic Budget → Code Generation Context

| ML Inference | Code Gen Harness |
|--------------|------------------|
| CPU budget per model | **Token budget per prompt** |
| Latency observation | **Tokens consumed / generation time** |
| Priority ordering | **Task priority (bugfix > feature > refactor)** |
| Load-based throttling | **Rate limit avoidance throttling** |

### Metalania Meta-Learning → Output Quality Drift

| ML Inference | Code Gen Harness |
|--------------|------------------|
| Feature drift detection | **Output quality score drift over time** |
| Retraining prediction | **Prompt template update trigger** |
| Hyperparameter suggestion | **Context window size / temperature tuning** |
| Model performance tracking | **Per-expert accuracy tracking across code tasks** |

### Amaranth Specialization → Code Task Experts

| ML Inference | Code Gen Harness |
|--------------|------------------|
| Domain-indexed experts | **Task-type indexed experts (bugfix/feature/test/doc/refactor)** |
| Gating network (MLP) | **Prompt complexity router** |
| Ensemble fusion | **Multi-expert output combination** |
| Zero catastrophic forgetting | **Prompt templates preserved across updates** |

---

## 7. World-Class Ceiling Benchmarks for Code Gen

| System | HumanEval | MBPP | Context | Active Params | Local |
|--------|-----------|------|---------|---------------|-------|
| GPT-4 | 87.0% | 87.3% | 128K | ~1.8T (est.) | ❌ |
| Claude 3.5 Opus | 84.3% | 85.5% | 200K | Unknown | ❌ |
| DeepSeek-Coder-V2 | 90.2% | 85.0% | 128K | 21B (of 236B) | ✅ (quantized) |
| Codestral (Mistral) | 81.1% | 83.5% | 32K | 22B | ✅ |
| CodeLlama 70B | 77.0% | 79.5% | 32K | 70B | ✅ (quantized) |
| StarCoder2 15B | 69.7% | 73.3% | 16K | 15B | ✅ |

### Key Insight for Zero-Billing
- **DeepSeek-Coder-1.3B**: 1.3B params, HumanEval 58.3% — runs on **512MB RAM**
- **DeepSeek-Coder-6.7B**: 6.7B params, HumanEval 73.8% — runs on **~4GB RAM**
- 1.3B variant fits our 512MB constraint with 4-bit quantization

---

## 8. Critical Patterns Summary

| # | Pattern | Source | Our Layer |
|---|---------|--------|-----------|
| 1 | Prompt complexity routing | Cursor, AgentCoder | L1: InputRouter |
| 2 | Context window budgeting | Cursor, DeepSeek | L2: ContextEngineer |
| 3 | Task-specific prompt templates | Cursor, AgentCoder | L3: PromptOptimizer |
| 4 | Circuit breaker failover | All systems | L4: ModelExecutor |
| 5 | Output quality scoring | Cursor, OpenCodeInterpreter | L5: OutputVerifier |
| 6 | Structured diff output | Cursor | L6: DiffGenerator |
| 7 | Key rotation + auto-recharge | Cursor, Continue.dev | L7: RechargeManager |
| 8 | Iterative refinement loop | OpenCodeInterpreter | L4+L5 retry |
| 9 | MoE expert routing | DeepSeek | Amaranth gating |
| 10 | Token budget allocation | All systems | Neuroplastic budget |

---

*Caveat: This document describes architectural patterns from world-class systems but has NOT been validated against production code gen workloads. Each pattern is documented with its source and mapped to our architecture. Claims of "ceiling-level" require benchmark comparison data which does not exist for this harness yet.*
